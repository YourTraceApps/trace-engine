// Package farapps is where each of the person's apps runs, on Windows and
// Linux: the list, their choices, adding an app to another computer, and
// showing one here. The Mac app has the same in Swift (AppsController).
package farapps

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"aigate/internal/adminclient"
	"aigate/internal/appwindow"
)

// Rule is the person's choice that an app runs on another computer. It has
// all it takes to open the app before any computer has been asked.
type Rule struct {
	Computer     string `json:"computer"`
	ComputerName string `json:"computerName"`
	App          string `json:"app"`
	Name         string `json:"name"`
	Local        string `json:"local,omitempty"` // its ID on this computer
}

// Place is where an app is: a computer, "" for this one, and its ID there.
type Place struct {
	ID       string `json:"id"`
	Computer string `json:"computer"`
	App      string `json:"app"`
	// Add is set when it would have to be added there first.
	Add bool `json:"add,omitempty"`
}

// Row is one app on the page.
type Row struct {
	Key    string  `json:"key"`
	Name   string  `json:"name"`
	Icon   string  `json:"icon,omitempty"` // a data URL
	Here   string  `json:"here,omitempty"` // its ID on this computer
	At     string  `json:"at"`             // the computer it runs on
	AtName string  `json:"at_name"`
	Places []Place `json:"places"`
	Moved  bool    `json:"moved"`
	Adding string  `json:"adding,omitempty"`
	Bring  bool    `json:"bring,omitempty"` // its logins can come too
}

// Computer is another computer.
type Computer struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Why    string `json:"why,omitempty"` // why its apps aren't listed
	CanAdd bool   `json:"can_add"`
	Store  int    `json:"store"` // how many apps it can add
}

// View is everything the page shows. Seq changes when it does.
type View struct {
	Seq       int        `json:"seq"`
	Looking   bool       `json:"looking"`
	Problem   string     `json:"problem,omitempty"`
	Note      string     `json:"note,omitempty"`
	Rows      []Row      `json:"rows"`
	Computers []Computer `json:"computers"`
}

// Apps keeps the list for one window.
type Apps struct {
	Client *adminclient.Client
	Dir    string

	mu            sync.Mutex
	seq           int
	looking       bool
	problem, note string
	mine          []appwindow.App
	members       []adminclient.PoolMember
	theirs        map[string][]appwindow.App
	why           map[string]string
	stores        map[string][]appwindow.StoreApp
	byName        map[string]map[string]appwindow.StoreApp
	asked         map[string]bool
	adding        map[string]string
}

func New(c *adminclient.Client, dir string) *Apps {
	return &Apps{Client: c, Dir: dir, theirs: map[string][]appwindow.App{}, why: map[string]string{}, stores: map[string][]appwindow.StoreApp{},
		byName: map[string]map[string]appwindow.StoreApp{}, asked: map[string]bool{}, adding: map[string]string{}}
}

// MARK: the choices

var ruleFile sync.Mutex

func rulesPath(dir string) string { return filepath.Join(dir, "app-rules.json") }

// Rules are the person's choices, by the app's key.
func Rules(dir string) map[string]Rule {
	r := map[string]Rule{}
	if b, err := os.ReadFile(rulesPath(dir)); err == nil {
		_ = json.Unmarshal(b, &r)
	}
	return r
}

func setRule(dir, key string, r *Rule) error {
	ruleFile.Lock()
	defer ruleFile.Unlock()
	all := Rules(dir)
	if r == nil {
		delete(all, key)
	} else {
		all[key] = *r
	}
	b, err := json.Marshal(all)
	if err != nil {
		return err
	}
	tmp := rulesPath(dir) + ".new"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, rulesPath(dir))
}

// MARK: names

// Key is what makes two apps the same one: systems give some a longer name.
func Key(name string) string {
	k := strings.ToLower(strings.TrimSpace(name))
	for _, end := range []string{" web browser", " esr", ".app"} {
		k = strings.TrimSuffix(k, end)
	}
	return k
}

// plain is a name without what differs between systems.
func plain(name string) string {
	n := strings.ToLower(name)
	for _, end := range []string{".app", " desktop", " for linux", " for windows", " web browser", " browser", " app"} {
		if len(n) > len(end) {
			n = strings.TrimSuffix(n, end)
		}
	}
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return -1
	}, n)
}

// otherNames are apps whose name in the store differs from the one here.
var otherNames = map[string]string{
	"zoomworkplace": "us.zoom.Zoom", "zoom": "us.zoom.Zoom", "vlcmediaplayer": "org.videolan.VLC", "obsstudio": "com.obsproject.Studio",
	"visualstudiocode": "com.visualstudio.code", "code": "com.visualstudio.code", "githubdesktop": "io.github.shiftey.Desktop",
	"mozillafirefox": "org.mozilla.firefox", "firefox": "org.mozilla.firefox", "mozillathunderbird": "org.mozilla.Thunderbird",
	"steam": "com.valvesoftware.Steam", "signal": "org.signal.Signal", "telegram": "org.telegram.desktop",
}

// MARK: the list

func (a *Apps) changed() { a.seq++ } // with mu held

// Look asks every computer for its apps, in the background.
func (a *Apps) Look() {
	a.mu.Lock()
	if a.looking {
		a.mu.Unlock()
		return
	}
	a.looking = true
	a.changed()
	a.mu.Unlock()
	go a.look()
}

func (a *Apps) look() {
	defer func() { a.mu.Lock(); a.looking = false; a.changed(); a.mu.Unlock() }()
	mine := appwindow.Installed()
	// The Start menu entries of moved apps are ours, not apps.
	ours := map[string]bool{}
	for _, r := range Rules(a.Dir) {
		ours[r.Name+" on "+r.ComputerName] = true
	}
	mine = slices.DeleteFunc(mine, func(x appwindow.App) bool { return ours[x.Name] })
	a.mu.Lock()
	a.mine = mine
	a.changed()
	a.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p, err := a.Client.Pool(ctx)
	if err != nil {
		return
	}
	a.mu.Lock()
	a.members = p.Members
	a.changed()
	a.mu.Unlock()
	var wg sync.WaitGroup
	for _, m := range p.Members {
		wg.Go(func() {
			apps, err := a.appsOn(ctx, m.ID)
			a.mu.Lock()
			delete(a.why, m.ID)
			if err != nil {
				a.why[m.ID] = err.Error()
				delete(a.theirs, m.ID)
			} else {
				a.theirs[m.ID] = apps
			}
			ask := err == nil && canAdd(m) && !a.asked[m.ID]
			if ask {
				a.asked[m.ID] = true
			}
			a.changed()
			a.mu.Unlock()
			if ask {
				go a.askStore(m.ID)
			}
		})
	}
	wg.Wait()
}

func canAdd(m adminclient.PoolMember) bool {
	return m.Status != nil && strings.HasPrefix(m.Status.System, "linux/")
}

func (a *Apps) link(ctx context.Context, id string) (*appwindow.Link, error) {
	c, err := a.Client.Window(ctx, id)
	if err != nil {
		return nil, err
	}
	return appwindow.NewLink(c), nil
}

func (a *Apps) appsOn(ctx context.Context, id string) ([]appwindow.App, error) {
	l, err := a.link(ctx, id)
	if err != nil {
		return nil, err
	}
	defer l.Close()
	var apps []appwindow.App
	return apps, ask(l, 15*time.Second, func() error { return l.Send("listApps", nil) }, "apps", &apps)
}

func (a *Apps) askStore(id string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	l, err := a.link(ctx, id)
	if err != nil {
		return
	}
	defer l.Close()
	var all []appwindow.StoreApp
	if ask(l, 15*time.Second, func() error { return l.Send("store", nil) }, "stored", &all) != nil || len(all) == 0 {
		return
	}
	by := map[string]appwindow.StoreApp{}
	for _, s := range all {
		by["id:"+s.ID] = s
		// Of two with one name, the one its own maker made.
		if old, ok := by[plain(s.Name)]; !ok || old.Maker == "" && s.Maker != "" {
			by[plain(s.Name)] = s
		}
	}
	a.mu.Lock()
	a.stores[id], a.byName[id] = all, by
	a.changed()
	a.mu.Unlock()
}

// ask sends something and waits for the message called want, reading its
// value into v. The other side says "installing" while it works; one from
// before a message existed says nothing at all.
func ask(l *appwindow.Link, limit time.Duration, send func() error, want string, v any) error {
	t := time.AfterFunc(limit, l.Close)
	defer t.Stop()
	if err := send(); err != nil {
		return errors.New("The other computer isn't answering.")
	}
	going := false
	for {
		m, _, err := l.Receive()
		if err != nil {
			if going {
				return errors.New("The connection ended. If it was being added, that carries on there.")
			}
			return errors.New("It didn't answer. Update Trace Engine on that computer if this goes on.")
		}
		if m == nil {
			continue
		}
		switch m.Name {
		case "installing":
			going = true
			t.Reset(time.Minute)
		case "problem":
			var why string
			m.Value(&why)
			return errors.New(why)
		case want:
			if v != nil && !m.Value(v) {
				return errors.New("The other computer's answer couldn't be read.")
			}
			return nil
		}
	}
}

// match is what a computer can add that is the same app as mine.
func (a *Apps) match(id string, x appwindow.App) (string, bool) {
	by := a.byName[id]
	if by == nil {
		return "", false
	}
	if s, ok := by["id:"+x.ID]; ok {
		return s.ID, true
	}
	p := plain(x.Name)
	if s, ok := by["id:"+otherNames[p]]; ok {
		return s.ID, true
	}
	// Every system has its own Calendar and its own Notes: a plain name
	// from Windows itself is not the store's app of that name.
	if plainOwn(x.ID) {
		return "", false
	}
	s, ok := by[p]
	return s.ID, ok
}

func plainOwn(id string) bool {
	l := strings.ToLower(id)
	return strings.HasPrefix(l, "microsoft.") || strings.HasPrefix(l, "windows.") || strings.HasPrefix(l, "microsoftwindows.")
}

// View is the page now.
func (a *Apps) View() View {
	a.mu.Lock()
	defer a.mu.Unlock()
	rules := Rules(a.Dir)
	v := View{Seq: a.seq, Looking: a.looking, Problem: a.problem, Note: a.note, Rows: []Row{}, Computers: []Computer{}}
	rows := map[string]*Row{}
	add := func(x appwindow.App, id, computer, here string) {
		k := Key(x.Name)
		if id != "" { // the same app can have another name there
			for _, m := range a.mine {
				if m.ID == x.ID || otherNames[plain(m.Name)] == x.ID {
					k = Key(m.Name)
				}
			}
		}
		r := rows[k]
		if r == nil {
			r = &Row{Key: k, Name: x.Name, At: id, AtName: computer}
			rows[k] = r
		}
		if r.Icon == "" && len(x.Icon) > 0 {
			r.Icon = "data:image/png;base64," + base64.StdEncoding.EncodeToString(x.Icon)
		}
		if here != "" {
			r.Here = here
		}
		if !slices.ContainsFunc(r.Places, func(p Place) bool { return p.ID == id }) {
			r.Places = append(r.Places, Place{ID: id, Computer: computer, App: x.ID})
		}
	}
	for _, x := range a.mine {
		add(x, "", "This computer", x.ID)
	}
	for _, m := range a.members {
		c := Computer{ID: m.ID, Name: m.Name, Why: a.why[m.ID], Store: len(a.stores[m.ID])}
		c.CanAdd = canAdd(m) && c.Why == ""
		v.Computers = append(v.Computers, c)
		for _, x := range a.theirs[m.ID] {
			add(x, m.ID, m.Name, "")
		}
	}
	for _, m := range a.members {
		if a.why[m.ID] != "" || !canAdd(m) {
			continue
		}
		for _, x := range a.mine {
			r := rows[Key(x.Name)]
			if slices.ContainsFunc(r.Places, func(p Place) bool { return p.ID == m.ID }) {
				continue
			}
			if id, ok := a.match(m.ID, x); ok {
				r.Places = append(r.Places, Place{ID: m.ID, Computer: m.Name, App: id, Add: true})
			}
		}
	}
	for k, rule := range rules {
		r := rows[k]
		// One its computer answered without is no longer there.
		if _, answered := a.theirs[rule.Computer]; r == nil && answered && a.adding[k] == "" && !strings.HasPrefix(rule.App, "web:") {
			continue
		}
		if r == nil {
			r = &Row{Key: k, Name: rule.Name}
			rows[k] = r
		}
		if i := slices.IndexFunc(r.Places, func(p Place) bool { return p.ID == rule.Computer }); i < 0 {
			r.Places = append(r.Places, Place{ID: rule.Computer, Computer: rule.ComputerName, App: rule.App})
		}
		r.At, r.AtName, r.Moved = rule.Computer, rule.ComputerName, true
		r.Bring = isFirefox(r.Here) && slices.ContainsFunc(a.members, func(m adminclient.PoolMember) bool { return m.ID == rule.Computer && canAdd(m) })
	}
	for k, r := range rows {
		r.Adding = a.adding[k]
		v.Rows = append(v.Rows, *r)
	}
	slices.SortFunc(v.Rows, func(x, y Row) int { return strings.Compare(strings.ToLower(x.Name), strings.ToLower(y.Name)) })
	return v
}

// Find is what a computer can add that fits what was typed, closest first.
func (a *Apps) Find(typed, computer string) []appwindow.StoreApp {
	a.mu.Lock()
	all := a.stores[computer]
	a.mu.Unlock()
	q, p := strings.ToLower(strings.TrimSpace(typed)), plain(typed)
	ranks := make([][]appwindow.StoreApp, 4)
	if p != "" {
		for _, s := range all {
			switch n := plain(s.Name); {
			case n == p:
				ranks[0] = append(ranks[0], s)
			case strings.HasPrefix(n, p):
				ranks[1] = append(ranks[1], s)
			case strings.Contains(n, p):
				ranks[2] = append(ranks[2], s)
			case strings.Contains(strings.ToLower(s.About), q):
				ranks[3] = append(ranks[3], s)
			}
		}
	}
	out := slices.Concat(ranks...)
	return append([]appwindow.StoreApp{}, out[:min(40, len(out))]...)
}

// MARK: moving

func (a *Apps) say(problem, note string) {
	a.mu.Lock()
	a.problem, a.note = problem, note
	a.changed()
	a.mu.Unlock()
}

// Choose makes an app run on computer, "" for this one, from now on.
func (a *Apps) Choose(key, computer string) error {
	for _, r := range a.View().Rows {
		if r.Key != key {
			continue
		}
		for _, p := range r.Places {
			if p.ID == computer {
				return a.move(r, p)
			}
		}
	}
	return errors.New("That app isn't on the list any more.")
}

// Get adds what the person picked to a computer, for the app here with this
// key or, when that is "", as an app of its own.
func (a *Apps) Get(key, computer, app, name string) error {
	r := Row{Key: Key(name), Name: name}
	var on string
	v := a.View()
	for _, x := range v.Rows {
		if key != "" && x.Key == key {
			r = x
		}
	}
	for _, c := range v.Computers {
		if c.ID == computer && c.CanAdd {
			on = c.Name
		}
	}
	if on == "" || r.Key == "" {
		return errors.New("That computer can't add apps now.")
	}
	return a.move(r, Place{ID: computer, Computer: on, App: app, Add: true})
}

func (a *Apps) move(r Row, p Place) error {
	a.say("", "")
	if !p.Add {
		return a.settle(r, p)
	}
	a.mu.Lock()
	if a.adding[r.Key] != "" {
		a.mu.Unlock()
		return nil
	}
	a.adding[r.Key] = p.Computer
	a.changed()
	a.mu.Unlock()
	go func() {
		err := a.install(p)
		if err == nil {
			err = a.settle(r, p)
		}
		a.mu.Lock()
		delete(a.adding, r.Key)
		a.changed()
		a.mu.Unlock()
		if err != nil {
			a.say(r.Name+" couldn't be added to "+p.Computer+". "+err.Error(), "")
			return
		}
		_, _ = a.Client.Used(context.Background(), "added", r.Name, p.Computer)
		a.Look()
	}()
	return nil
}

func (a *Apps) install(p Place) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
	defer cancel()
	l, err := a.link(ctx, p.ID)
	if err != nil {
		return err
	}
	defer l.Close()
	return ask(l, 15*time.Second, func() error { return l.SendValue("install", p.App) }, "installed", nil)
}

// settle writes the choice down, and makes the app's usual icon follow it.
func (a *Apps) settle(r Row, p Place) error {
	if p.ID == "" {
		old, had := Rules(a.Dir)[r.Key]
		if err := setRule(a.Dir, r.Key, nil); err != nil {
			return errors.New("That choice couldn't be saved.")
		}
		if had {
			_ = unhook(a.Dir, r.Key, old)
		}
	} else {
		rule := Rule{Computer: p.ID, ComputerName: p.Computer, App: p.App, Name: r.Name, Local: r.Here}
		if old, had := Rules(a.Dir)[r.Key]; had {
			_ = unhook(a.Dir, r.Key, old)
		}
		if err := setRule(a.Dir, r.Key, &rule); err != nil {
			return errors.New("That choice couldn't be saved.")
		}
		icon, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(r.Icon, "data:image/png;base64,"))
		if err := hook(a.Dir, r.Key, rule, icon); err != nil {
			a.say("", r.Name+" is set to run on "+p.Computer+". Open it from here: its usual icon couldn't be changed.")
		}
	}
	a.mu.Lock()
	a.changed()
	a.mu.Unlock()
	return nil
}
