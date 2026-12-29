package server

import (
	"cmp"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"time"

	"aigate/internal/apierr"
	"aigate/internal/jobs"
	"aigate/internal/store"
)

// history is what the Activity page shows for one stretch of time.
type history struct {
	Range string `json:"range"`
	// Apps is every app with something in this stretch, for the filter.
	Apps    []string      `json:"apps"`
	Answers []appActivity `json:"answers"`
	Jobs    []historyJob  `json:"jobs"`
	Bars    []historyBar  `json:"bars"`
	// Total counts the answers and JobCount the jobs, also those past the
	// most the page lists.
	Total    int `json:"total"`
	JobCount int `json:"job_count"`
	// Uses is what the person used on another computer, and UseCount how
	// many times.
	Uses     []useView `json:"uses"`
	UseCount int       `json:"use_count"`
}

type useView struct {
	ID       int64      `json:"id"`
	Kind     string     `json:"kind"` // app, added or storage
	App      string     `json:"app"`
	Computer string     `json:"computer"`
	Began    time.Time  `json:"began"`
	Ended    *time.Time `json:"ended"`
}

type historyJob struct {
	jobs.View
	App string `json:"app,omitempty"`
}

// historyBar is an hour, a day or a month.
type historyBar struct {
	At      time.Time `json:"at"`
	Answers int       `json:"answers"`
	Jobs    int       `json:"jobs"`
	Uses    int       `json:"uses"`
}

const maxHistoryJobs, maxHistoryUses = 100, 100

// stretch is where a named range begins, and how to step through it. The
// gateway runs on the owner's computer, so its days are theirs.
func stretch(name string, now time.Time, first time.Time) (from time.Time, next func(time.Time) time.Time) {
	y, m, d := now.Date()
	day := func(back int) time.Time { return time.Date(y, m, d-back, 0, 0, 0, 0, now.Location()) }
	byDay := func(t time.Time) time.Time { return t.AddDate(0, 0, 1) }
	switch name {
	case "today":
		return day(0), func(t time.Time) time.Time { return t.Add(time.Hour) }
	case "week":
		return day(6), byDay
	case "month":
		return day(29), byDay
	}
	if first.IsZero() || !first.Before(day(29)) {
		return day(29), byDay
	}
	f := first.In(now.Location())
	if first.After(day(60)) {
		return time.Date(f.Year(), f.Month(), f.Day(), 0, 0, 0, 0, now.Location()), byDay
	}
	return time.Date(f.Year(), f.Month(), 1, 0, 0, 0, 0, now.Location()), func(t time.Time) time.Time { return t.AddDate(0, 1, 0) }
}

// look puts a stretch of the kept history together with the jobs going on.
func look(cfg Config, rt *router, name, app string, now time.Time) (history, error) {
	h := history{Range: name, Apps: []string{}, Answers: []appActivity{}, Jobs: []historyJob{}, Bars: []historyBar{}, Uses: []useView{}}
	var since time.Time
	if name == "today" || name == "week" || name == "month" {
		since, _ = stretch(name, now, time.Time{})
	} else {
		h.Range, since = "all", time.Unix(0, 0)
	}
	answers, err := cfg.Store.AnswersSince(since)
	if err != nil {
		return h, err
	}
	past, err := cfg.Store.JobsSince(since)
	if err != nil {
		return h, err
	}
	uses, err := cfg.Store.UsesSince(since)
	if err != nil {
		return h, err
	}
	live := map[string]jobs.View{}
	if rt != nil && rt.jobs != nil {
		for _, v := range rt.jobs.keeper.List(jobs.Who{All: true}) {
			live[v.ID] = v
		}
	}

	first := now
	if len(answers) > 0 {
		first = answers[0].At
	}
	if len(past) > 0 && past[len(past)-1].Started.Before(first) {
		first = past[len(past)-1].Started
	}
	if len(uses) > 0 && uses[len(uses)-1].Began.Before(first) {
		first = uses[len(uses)-1].Began
	}
	from, next := stretch(name, now, first)
	for t := from; !t.After(now); t = next(t) {
		h.Bars = append(h.Bars, historyBar{At: t})
	}
	bar := func(t time.Time) *historyBar {
		i, exact := slices.BinarySearchFunc(h.Bars, t, func(b historyBar, t time.Time) int { return b.At.Compare(t) })
		if !exact {
			i--
		}
		return &h.Bars[min(max(i, 0), len(h.Bars)-1)]
	}
	seen := func(a string) bool {
		if a != "" && !slices.Contains(h.Apps, a) {
			h.Apps = append(h.Apps, a)
		}
		return app == "" || a == app
	}

	for _, a := range answers {
		if !seen(a.App) {
			continue
		}
		h.Total += a.N
		bar(a.At).Answers += a.N
		i := slices.IndexFunc(h.Answers, func(x appActivity) bool { return x.App == a.App })
		if i < 0 {
			h.Answers, i = append(h.Answers, appActivity{App: a.App}), len(h.Answers)
		}
		x := &h.Answers[i]
		if a.Last.After(x.At) {
			x.At = a.Last.UTC()
		}
		if j := slices.IndexFunc(x.Where, func(p answerPlace) bool { return p.Name == a.By }); j >= 0 {
			x.Where[j].Done += a.N
		} else {
			x.Where = append(x.Where, answerPlace{Name: a.By, Done: a.N})
		}
	}
	slices.SortStableFunc(h.Answers, func(a, b appActivity) int { return b.At.Compare(a.At) })
	for _, p := range past {
		if !seen(p.App) {
			continue
		}
		h.JobCount++
		bar(p.Started).Jobs++
		if len(h.Jobs) == maxHistoryJobs {
			continue
		}
		v, going := live[p.ID]
		if !going {
			if json.Unmarshal([]byte(p.View), &v) != nil {
				continue
			}
			if v.State == jobs.StateRunning {
				v.State = jobs.StateStopped // Trace Engine closed under it
			}
		}
		h.Jobs = append(h.Jobs, historyJob{v, p.App})
	}
	for _, u := range uses {
		if !seen(u.App) {
			continue
		}
		h.UseCount++
		bar(u.Began).Uses++
		if len(h.Uses) == maxHistoryUses {
			continue
		}
		v := useView{ID: u.ID, Kind: u.Kind, App: u.App, Computer: u.Computer, Began: u.Began}
		if !u.Ended.IsZero() {
			v.Ended = &u.Ended
		}
		h.Uses = append(h.Uses, v)
	}
	slices.SortFunc(h.Apps, cmp.Compare[string])
	return h, nil
}

// keepJob saves a job when it begins and again when it ends.
func (h *jobHost) keepJob(v jobs.View) {
	app := ""
	if v.Owner != "" {
		gs, err := h.cfg.Store.List()
		if i := slices.IndexFunc(gs, func(g store.Grant) bool { return g.ID == v.Owner }); err == nil && i >= 0 {
			app = gs[i].AppName
		}
	}
	v.Errors = nil // may quote the person's files
	b, err := json.Marshal(v)
	if err == nil {
		err = h.cfg.Store.SaveJob(store.PastJob{ID: v.ID, App: app, Started: v.CreatedAt, View: string(b)})
	}
	if err != nil {
		h.rt.log("a job could not be added to the history", "err", err)
	}
}

func historyRoutes(cfg Config, rt *router, mux *http.ServeMux) {
	mux.HandleFunc("GET /admin/activity", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		h, err := look(cfg, rt, q.Get("range"), q.Get("app"), time.Now())
		if err != nil {
			apierr.Write(w, http.StatusInternalServerError, "server_error", "internal", "The history could not be read or changed.")
			return
		}
		writeJSON(w, http.StatusOK, h)
	})
	mux.HandleFunc("POST /admin/uses", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Kind     string `json:"kind"`
			App      string `json:"app"`
			Computer string `json:"computer"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in) != nil || in.Computer == "" ||
			!slices.Contains([]string{"app", "added", "storage"}, in.Kind) || (in.App == "") != (in.Kind == "storage") {
			apierr.Write(w, http.StatusBadRequest, "invalid_request_error", "bad_request", "Say what was used, and on which computer.")
			return
		}
		id, err := cfg.Store.AddUse(store.Use{Kind: in.Kind, App: in.App, Computer: in.Computer, Began: time.Now()})
		if err != nil {
			apierr.Write(w, http.StatusInternalServerError, "server_error", "internal", "The history could not be read or changed.")
			return
		}
		writeJSON(w, http.StatusOK, map[string]int64{"id": id})
	})
	mux.HandleFunc("POST /admin/uses/{id}/end", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err == nil {
			err = cfg.Store.EndUse(id, time.Now())
		}
		if err != nil {
			apierr.Write(w, http.StatusBadRequest, "invalid_request_error", "bad_request", "The history could not be read or changed.")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("DELETE /admin/activity", func(w http.ResponseWriter, r *http.Request) {
		var going []string
		if rt != nil {
			rt.active.forget()
			if rt.jobs != nil {
				for _, v := range rt.jobs.keeper.List(jobs.Who{All: true}) {
					if v.State == jobs.StateRunning {
						going = append(going, v.ID)
					}
				}
			}
		}
		if err := cfg.Store.ClearActivity(going); err != nil {
			apierr.Write(w, http.StatusInternalServerError, "server_error", "internal", "The history could not be read or changed.")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}
