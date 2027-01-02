package server

import (
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"aigate/internal/brand"
	"aigate/internal/pool"
	"aigate/internal/presence"
	"aigate/internal/rules"
	"aigate/internal/store"
)

// poolError writes the flat {"code","message"} shape the Settings window
// reads for pool problems.
func poolError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]string{"code": code, "message": message})
}

// phoneView is a phone as the Computers tab lists it. The key's hash never
// leaves the store.
type phoneView struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	AddedBy string    `json:"added_by"`
	AddedAt time.Time `json:"added_at"`
}

type poolMemberView struct {
	ID      string          `json:"id"`
	Name    string          `json:"name"`
	Addr    string          `json:"addr"`
	AddedAt time.Time       `json:"added_at"`
	Status  *poolStatusView `json:"status"`
}

// poolStatusView is what the Computers tab shows of a member's last status.
type poolStatusView struct {
	Away bool `json:"away"`
	// CanWake is whether this computer knows how to wake it, and Waking how
	// that is going: "", "waking" or "failed".
	CanWake bool   `json:"can_wake"`
	Waking  string `json:"waking"`
	// Version says how its Trace Engine compares with this one: "older",
	// "newer", or "" when they do the same things.
	Version  string   `json:"version"`
	Busy     int      `json:"busy"`
	Models   []string `json:"models"`
	MemoryGB float64  `json:"memory_gb"`
	Cores    int      `json:"cores"`
	GPU      bool     `json:"gpu"`
	// Graphics is the card or chip, GraphicsGB its own memory and GPUCores
	// how many cores it has, where the system says.
	Graphics   string `json:"graphics"`
	GraphicsGB int    `json:"graphics_gb"`
	GPUCores   int    `json:"gpu_cores"`
	// FreeDiskGB is the free space on the disk that holds its models.
	FreeDiskGB float64 `json:"free_disk_gb"`
	// System is its kind, such as linux/amd64.
	System string `json:"system"`
	// Hardware is what the computer brings, as hardwareLine says it.
	Hardware string `json:"hardware"`
	// Sharing and Why are the member's verdict under its own rules: why is
	// a rules.Why code, "" while sharing.
	Sharing bool   `json:"sharing"`
	Why     string `json:"why"`
	// Fetching is the model the member is downloading in the background.
	Fetching *fetchingView `json:"fetching"`
}

type fetchingView struct {
	Model   string  `json:"model"`
	Percent float64 `json:"percent"`
}

func statusView(ms pool.MemberStatus) *poolStatusView {
	v := &poolStatusView{Away: ms.Away, Busy: clampBusy(ms.Status.Busy), Models: []string{},
		MemoryGB: ms.Status.MemoryGB, Cores: max(0, min(ms.Status.Cores, 4096)), GPU: ms.Status.GPU, Sharing: ms.Status.Sharing, Why: whyCode(ms.Status),
		Hardware: hardwareLine(ms.Status.MemoryGB, ms.Status.Graphics, ms.Status.GraphicsGB)}
	if plainCard(ms.Status.Graphics) {
		v.Graphics, v.GraphicsGB = ms.Status.Graphics, max(0, min(ms.Status.GraphicsGB, 4096))
	}
	if f := strings.SplitN(ms.Status.System, "/", 3); len(f) >= 2 && len(ms.Status.System) < 64 {
		v.System = f[0] + "/" + f[1]
	}
	v.GPUCores = max(0, min(ms.Status.GPUCores, 4096))
	v.FreeDiskGB = math.Max(0, math.Min(ms.Status.FreeDiskGB, 1e6))
	for _, m := range ms.Status.Models {
		if validModel(m.Name) {
			v.Models = append(v.Models, m.Name)
		}
	}
	if f := ms.Status.Fetching; f != nil && validModel(f.Model) {
		v.Fetching = &fetchingView{Model: f.Model, Percent: math.Max(0, math.Min(100, math.Round(f.Percent)))}
	}
	return v
}

// versionNote compares a member's Trace Engine with this one. Versions that
// differ only in their last number do the same things. 0.4.0 didn't say its
// version, but says how to wake it; the ones before said neither.
func versionNote(s pool.Status, mine string) string {
	part := func(v string) (n int, ok bool) {
		f := strings.Split(v, ".")
		if len(f) != 3 {
			return 0, false
		}
		a, err1 := strconv.Atoi(f[0])
		b, err2 := strconv.Atoi(f[1])
		return a*10000 + b, err1 == nil && err2 == nil && a >= 0 && b >= 0 && b < 10000
	}
	v := s.Version
	if v == "" {
		v = "0.3.0"
		if len(s.Wake) > 0 {
			v = "0.4.0"
		}
	}
	theirs, ok1 := part(v)
	ours, ok2 := part(mine)
	switch {
	case !ok1 || !ok2 || theirs == ours:
		return ""
	case theirs < ours:
		return "older"
	}
	return "newer"
}

// whyCode is a member's reason, passed on only when it is one of the known
// codes, so the window never shows text a member made up.
func whyCode(s pool.Status) string {
	if s.Sharing {
		return ""
	}
	switch w := rules.Why(s.Why); w {
	case rules.WhyOff, rules.WhyPaused, rules.WhyInUse, rules.WhyBattery, rules.WhyNotRead:
		return string(w)
	}
	return ""
}

// poolRoutes mounts /admin/pool/*. Without a pool node the routes are not
// registered and fall through to the unknown-route 404.
func poolRoutes(cfg Config, rt *router, mux *http.ServeMux) {
	n := cfg.Pool
	if n == nil {
		return
	}
	internal := func(w http.ResponseWriter) {
		poolError(w, http.StatusInternalServerError, "server_error", "Trace Engine couldn't finish that. Try again.")
	}
	ok := func(w http.ResponseWriter) { writeJSON(w, http.StatusOK, map[string]bool{"ok": true}) }

	// This computer's rules: from the watcher when there is one, else read
	// from the store at the defaults for a desktop.
	reading := func() presence.Reading {
		if cfg.Rules != nil {
			return cfg.Rules.Reading()
		}
		return presence.Reading{}
	}
	source := rulesSource(n)
	current := func() (rules.Rules, rules.Sources, error) {
		suggested, set := source()
		return rules.LoadFrom(cfg.Store, reading().HasBattery, suggested, set)
	}
	// change loads the rules in use, applies the person's choice c and the
	// pause to them, saves only c and the pause (so a rule never chosen
	// keeps following a suggestion or the default), then
	// tells the watcher and the other computers. rules.SaveChoice runs its
	// own store update, so it is not called inside one.
	var rulesMu sync.Mutex
	change := func(w http.ResponseWriter, c rules.Set, pause func(*time.Time)) {
		rulesMu.Lock()
		defer rulesMu.Unlock()
		r, _, err := current()
		if err != nil {
			internal(w)
			return
		}
		if c.Share != nil {
			r.Share = *c.Share
		}
		if c.OnlyIdle != nil {
			r.OnlyIdle = *c.OnlyIdle
		}
		if c.NotOnBattery != nil {
			r.NotOnBattery = *c.NotOnBattery
		}
		if c.MaxMemoryPct != nil {
			r.MaxMemoryPct = *c.MaxMemoryPct
		}
		if pause != nil {
			pause(&r.PausedUntil)
		}
		switch err := rules.SaveChoice(cfg.Store, c, r.PausedUntil); {
		case err == nil:
		case errors.Is(err, rules.ErrBadMemoryPct):
			poolError(w, http.StatusBadRequest, "bad_memory_pct", "Choose 25%, 50%, 75% or 90% of memory.")
			return
		default:
			internal(w)
			return
		}
		if cfg.Rules != nil {
			cfg.Rules.Reload()
		}
		n.Nudge()
		ok(w)
	}

	mux.HandleFunc("GET /admin/pool", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("screen") == "1" {
			n.ScreenHere() // an app that can show another computer's request
		}
		ms, err := cfg.Store.Members()
		if err != nil {
			internal(w)
			return
		}
		live := map[string]pool.MemberStatus{}
		for _, x := range n.Live() {
			live[x.Member.ID] = x
		}
		computerName := func(id, name string) string { return name }
		phoneName := computerName
		if extension.Names != nil {
			if c, p := extension.Names(n); c != nil && p != nil {
				computerName, phoneName = c, p
			}
		}
		members := []poolMemberView{}
		for _, m := range ms {
			x, ok := live[m.ID]
			if !ok {
				x = pool.MemberStatus{Member: m, Away: true}
			}
			members = append(members, poolMemberView{ID: m.ID, Name: computerName(m.ID, m.Name), Addr: m.Addr,
				AddedAt: m.AddedAt, Status: statusView(x)})
			if v := members[len(members)-1].Status; v.Away {
				v.CanWake, v.Waking = n.CanWake(m.ID), n.Waking(m.ID)
			} else {
				v.Version = versionNote(x.Status, brand.Version)
			}
		}
		var last, fallback any
		if rt != nil {
			if a := rt.last.Load(); a != nil {
				last = map[string]any{"by": a.by, "at": a.at}
			}
			if f := rt.currentFallback(ModelInUse(cfg.Store, n)); f != nil && len(ms) > 0 {
				fb := map[string]string{"asked": f.asked, "using": f.using}
				if f.why != "" {
					fb["why"] = f.why
				}
				fallback = fb
			}
		}
		id, name := n.Self()
		name = computerName(id, name)
		card, cardGB := graphics(thisSystem())
		hardware := hardwareLine(memoryGB(cfg, thisSystem), card, cardGB)
		js := n.JoinState()
		join := map[string]any{
			"open": js.Open, "code": js.Code, "from_name": js.FromName,
			"confirmed": js.Confirmed, "joined": js.Joined, "until": nil, "expected": js.Expected, "asked": js.Asked,
			"error": js.Error,
		}
		if js.Open {
			join["until"] = js.Until
		}
		rd := reading()
		rl, src, err := current()
		srcView := any(src)
		if err != nil {
			srcView = nil
		}
		if cfg.Rules != nil {
			if wr, loaded := cfg.Rules.Rules(); loaded {
				rl, err = wr, nil
			}
		}
		if err != nil {
			internal(w)
			return
		}
		sharing := map[string]any{"ok": true, "why": ""}
		if cfg.Rules != nil {
			okNow, why := cfg.Rules.Now()
			sharing = map[string]any{"ok": okNow, "why": string(why)}
		}
		if n.Paused() {
			// The extension paused answers: shown as this computer's own
			// pause is.
			sharing = map[string]any{"ok": false, "why": string(rules.WhyPaused)}
		}
		var pausedUntil any
		if rl.PausedUntil.After(time.Now()) {
			pausedUntil = rl.PausedUntil
		}
		phones, err := cfg.Store.Phones()
		if err != nil {
			internal(w)
			return
		}
		phoneViews := []phoneView{}
		for _, p := range phones {
			phoneViews = append(phoneViews, phoneView{ID: p.ID, Name: phoneName(p.ID, p.Name), AddedBy: p.AddedBy, AddedAt: p.AddedAt})
		}
		ps := n.PhonePairingState()
		phonePairing := map[string]any{
			"open": ps.Open, "url": ps.URL, "until": nil, "phone_name": ps.PhoneName,
			"code": ps.Code, "allowed": ps.Allowed, "phone_id": ps.PhoneID,
		}
		if ps.Open {
			phonePairing["until"] = ps.Until
		}
		reply := map[string]any{
			"self": map[string]any{"id": id, "name": name, "hardware": hardware,
				"memory_gb": memoryGB(cfg, thisSystem), "cores": runtime.NumCPU(),
				"graphics": card, "graphics_gb": cardGB, "gpu_cores": thisSystem().GPUCores,
				"free_disk_gb": cfg.FreeDisk()},
			"members":       members,
			"phones":        phoneViews,
			"phone_pairing": phonePairing,
			"join":          join,
			"last_answer":   last,
			"fallback":      fallback,
			"rules": map[string]any{
				"share": rl.Share, "only_idle": rl.OnlyIdle, "not_on_battery": rl.NotOnBattery,
				"max_memory_pct": rl.MaxMemoryPct, "paused_until": pausedUntil, "stay_awake": rl.StayAwake, "combine": rl.Combine, "auto_wake": rl.AutoWake,
				"source": srcView,
			},
			"sharing_now": sharing,
			"jobs":        rt != nil && rt.jobs != nil && rt.jobs.on(),
			"findable":    n.Findable(),
			"laptop":      rd.HasBattery,
			"idle_known":  rd.IdleKnown,
		}
		var own *pool.Hosting
		if rt != nil && rt.cmb != nil {
			own = rt.cmb.hostingNow()
		}
		if v := splitNow(id, own, n.Live()); v != nil {
			reply["split"] = v
		}
		if extension.PoolReply != nil {
			if err := extension.PoolReply(cfg, reply); err != nil {
				internal(w)
				return
			}
		}
		writeJSON(w, http.StatusOK, reply)
	})
	mux.HandleFunc("GET /admin/pool/where", whereRoute(rt, n))
	mux.HandleFunc("PUT /admin/pool/rules", func(w http.ResponseWriter, r *http.Request) {
		var body rules.Set
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			poolError(w, http.StatusBadRequest, "bad_request", "Send the rules as JSON.")
			return
		}
		// Rules an extension sets are not changed here; pausing stays
		// with whoever is at the computer.
		if extension.RefuseRules != nil && extension.RefuseRules(n, w) {
			return
		}
		change(w, body, nil)
	})
	newWindowHost(cfg).routes(mux)
	cfg.storage.routes(mux)
	historyRoutes(cfg, rt, mux)
	// What apps asked lately, for the owner's own window.
	mux.HandleFunc("GET /admin/requests", func(w http.ResponseWriter, r *http.Request) {
		out := []recentRequest{}
		if rt != nil {
			out = rt.active.requests()
		}
		writeJSON(w, http.StatusOK, out)
	})
	mux.HandleFunc("GET /admin/pool/jobs", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]bool{"on": rt.jobs != nil && rt.jobs.on()})
	})
	mux.HandleFunc("PUT /admin/pool/jobs", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			On *bool `json:"on"`
		}
		if json.NewDecoder(r.Body).Decode(&in) != nil || in.On == nil {
			poolError(w, http.StatusBadRequest, "bad_request", "Say whether this computer runs jobs.")
			return
		}
		if extension.RefuseRules != nil && extension.RefuseRules(n, w) {
			return
		}
		if rt.jobs == nil || rt.jobs.turn(*in.On) != nil {
			internal(w)
			return
		}
		n.Nudge()
		ok(w)
	})
	mux.HandleFunc("POST /admin/pool/pause", func(w http.ResponseWriter, r *http.Request) {
		change(w, rules.Set{}, func(t *time.Time) { *t = time.Now().Add(rules.PauseFor) })
	})
	mux.HandleFunc("DELETE /admin/pool/pause", func(w http.ResponseWriter, r *http.Request) {
		change(w, rules.Set{}, func(t *time.Time) { *t = time.Time{} })
	})
	mux.HandleFunc("POST /admin/pool/join", func(w http.ResponseWriter, r *http.Request) {
		if err := n.OpenJoin(); refused(w, err) {
			return
		} else if err != nil {
			poolError(w, http.StatusInternalServerError, "join_failed", "Could not start waiting for another computer. Try again.")
			return
		}
		ok(w)
	})
	mux.HandleFunc("DELETE /admin/pool/join", func(w http.ResponseWriter, r *http.Request) {
		n.CloseJoin()
		ok(w)
	})
	mux.HandleFunc("POST /admin/pool/join/confirm", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Code string `json:"code"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			poolError(w, http.StatusBadRequest, "bad_request", "Send the code as JSON.")
			return
		}
		switch err := n.ConfirmCode(body.Code); {
		case err == nil:
			rt.jobs.turnOnFirst()
			ok(w)
		case errors.Is(err, pool.ErrCodeMismatch):
			poolError(w, http.StatusConflict, "code_mismatch", "That isn't the code on your other computer. Check it and try again.")
		case errors.Is(err, pool.ErrNoHello):
			poolError(w, http.StatusNotFound, "no_hello", "No computer has asked to add this one yet.")
		default:
			internal(w)
		}
	})
	mux.HandleFunc("POST /admin/pool/join/reject", func(w http.ResponseWriter, r *http.Request) {
		n.RejectHello()
		ok(w)
	})
	mux.HandleFunc("GET /admin/pool/nearby", func(w http.ResponseWriter, r *http.Request) {
		ws, err := n.Nearby(r.Context())
		if err != nil {
			poolError(w, http.StatusBadGateway, "nearby_failed", "Could not look for nearby computers. Try again.")
			return
		}
		out := []map[string]string{}
		for _, x := range ws {
			out = append(out, map[string]string{"id": x.ID, "name": x.Name})
		}
		writeJSON(w, http.StatusOK, out)
	})
	mux.HandleFunc("GET /admin/pool/around", func(w http.ResponseWriter, r *http.Request) {
		near, others, err := n.Around(r.Context())
		if err != nil {
			poolError(w, http.StatusBadGateway, "nearby_failed", "Could not look for nearby computers. Try again.")
			return
		}
		ready, rest := []map[string]string{}, []map[string]string{}
		for _, x := range near {
			ready = append(ready, map[string]string{"id": x.ID, "name": x.Name})
		}
		for _, x := range others {
			rest = append(rest, map[string]string{"id": x.Host, "name": x.Name})
		}
		writeJSON(w, http.StatusOK, map[string]any{"computers": ready, "others": rest})
	})
	mux.HandleFunc("PUT /admin/pool/findable", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			On *bool `json:"on"`
		}
		if json.NewDecoder(r.Body).Decode(&in) != nil || in.On == nil {
			poolError(w, http.StatusBadRequest, "bad_request", "Say whether other computers can find this one.")
			return
		}
		if n.SetFindable(*in.On) != nil {
			internal(w)
			return
		}
		ok(w)
	})
	mux.HandleFunc("POST /admin/pool/hello/{id}", func(w http.ResponseWriter, r *http.Request) {
		if refused(w, n.Refuses(pool.ChangeHello, "")) {
			return
		}
		// The address comes from discovery, never from the window.
		target, err := n.Find(r.Context(), r.PathValue("id"))
		if err != nil && !errors.Is(err, pool.ErrNotNearby) {
			poolError(w, http.StatusBadGateway, "nearby_failed", "Could not look for nearby computers. Try again.")
			return
		}
		if err != nil {
			poolError(w, http.StatusNotFound, "not_nearby", "That computer can't be found any more. Check Trace Engine is open on it.")
			return
		}
		code, err := n.Hello(r.Context(), target)
		switch {
		case err == nil:
			writeJSON(w, http.StatusOK, map[string]string{"code": code})
		case errors.Is(err, pool.ErrBusy):
			poolError(w, http.StatusConflict, "busy", "That computer is already pairing with another computer. Try again in a moment.")
		case errors.Is(err, pool.ErrJoinClosed):
			poolError(w, http.StatusConflict, "join_closed", "That computer isn't taking new connections right now. Check Trace Engine is open on it, then try again.")
		case errors.Is(err, pool.ErrCertChanged):
			poolError(w, http.StatusConflict, "changed", "That computer changed while pairing. Start again.")
		default:
			internal(w)
		}
	})
	mux.HandleFunc("POST /admin/pool/approve/{id}", func(w http.ResponseWriter, r *http.Request) {
		// Approve can wait about two minutes for the other computer to
		// confirm; the request context ends it if the window goes away.
		switch err := n.Approve(r.Context(), r.PathValue("id")); {
		case err == nil:
			rt.jobs.turnOnFirst()
			n.Nudge()
			ok(w)
		case refused(w, err):
		case errors.Is(err, pool.ErrJoinClosed):
			poolError(w, http.StatusConflict, "join_closed", "That computer stopped waiting. Ask it to join again.")
		case errors.Is(err, pool.ErrNoHello):
			poolError(w, http.StatusNotFound, "no_hello", "Choose that computer again.")
		case errors.Is(err, pool.ErrNotConfirmed):
			poolError(w, http.StatusConflict, "not_confirmed", "The other computer didn't confirm the code. Try again.")
		case errors.Is(err, pool.ErrRejected):
			poolError(w, http.StatusConflict, "rejected", "The other computer said the codes don't match.")
		case errors.Is(err, pool.ErrCertChanged):
			poolError(w, http.StatusConflict, "changed", "That computer changed while pairing. Start again.")
		default:
			internal(w)
		}
	})
	mux.HandleFunc("POST /admin/pool/members/{id}/wake", func(w http.ResponseWriter, r *http.Request) {
		ms, err := cfg.Store.Members()
		if err != nil {
			internal(w)
			return
		}
		for _, m := range ms {
			if m.ID != r.PathValue("id") {
				continue
			}
			if !n.Wake(m) {
				poolError(w, http.StatusConflict, "cant_wake", "Wake "+m.Name+" yourself this once. This computer learns how to while the other one is awake.")
				return
			}
			ok(w)
			return
		}
		poolError(w, http.StatusNotFound, "not_found", "That computer isn't one of yours.")
	})
	mux.HandleFunc("DELETE /admin/pool/members/{id}", func(w http.ResponseWriter, r *http.Request) {
		switch err := n.Remove(r.PathValue("id")); {
		case err == nil:
			ok(w)
		case refused(w, err):
		case errors.Is(err, store.ErrNoMember):
			poolError(w, http.StatusNotFound, "not_found", "That computer isn't one of yours.")
		default:
			internal(w)
		}
	})
	mux.HandleFunc("POST /admin/phones/pair", func(w http.ResponseWriter, r *http.Request) {
		inv, err := n.OpenPhonePairing()
		if refused(w, err) {
			return
		}
		if err != nil {
			poolError(w, http.StatusInternalServerError, "pair_failed", "Could not start adding a phone or laptop. Try again.")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"url": inv.URL, "until": inv.Until})
	})
	mux.HandleFunc("DELETE /admin/phones/pair", func(w http.ResponseWriter, r *http.Request) {
		n.ClosePhonePairing()
		ok(w)
	})
	mux.HandleFunc("POST /admin/phones/pair/allow", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Code string `json:"code"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			poolError(w, http.StatusBadRequest, "bad_request", "Send the code as JSON.")
			return
		}
		switch err := n.AllowPhone(body.Code); {
		case err == nil:
			ok(w)
		case errors.Is(err, pool.ErrNoPhoneWaiting):
			poolError(w, http.StatusConflict, "no_phone_waiting", "No phone is waiting to be allowed.")
		case errors.Is(err, pool.ErrCodeChanged):
			poolError(w, http.StatusConflict, "code_changed", "The code changed. Check the new one and try again.")
		default:
			internal(w)
		}
	})
	mux.HandleFunc("POST /admin/phones/pair/reject", func(w http.ResponseWriter, r *http.Request) {
		n.RejectPhone()
		ok(w)
	})
	mux.HandleFunc("DELETE /admin/phones/{id}", func(w http.ResponseWriter, r *http.Request) {
		switch err := n.RemovePhone(r.PathValue("id")); {
		case err == nil:
			ok(w)
		case refused(w, err):
		case errors.Is(err, store.ErrNoPhone):
			poolError(w, http.StatusNotFound, "not_found", "That phone isn't one of yours.")
		default:
			internal(w)
		}
	})
}

// followRules makes w's rules follow the extension's source, and reloads
// them whenever the extension says its answer changed.
func followRules(n *pool.Node, w *rules.Watcher) {
	if extension.RulesSource == nil {
		return
	}
	w.SetSource(extension.RulesSource(n))
	if extension.RulesKey == nil {
		return
	}
	var mu sync.Mutex
	last := extension.RulesKey(n)
	n.OnChange(func() {
		now := extension.RulesKey(n)
		mu.Lock()
		same := now == last
		last = now
		mu.Unlock()
		if !same {
			w.Reload()
		}
	})
}

// rulesSource is the extension's say on this computer's rules: nothing
// without one.
func rulesSource(n *pool.Node) rules.Source {
	if extension.RulesSource == nil {
		return func() (rules.Set, *rules.Set) { return rules.Set{}, nil }
	}
	return extension.RulesSource(n)
}
