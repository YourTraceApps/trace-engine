package server

import (
	"context"
	"slices"
	"sync"
	"time"

	"aigate/internal/auth"
)

// maxActive is how many apps the activity list keeps.
const maxActive = 50

// activity is which computers answered each app since Trace Engine started.
// It holds names and counts, never what was asked, and only in memory.
type activity struct {
	mu   sync.Mutex
	apps []appActivity
}

type appActivity struct {
	App   string        `json:"app"`
	At    time.Time     `json:"at"`
	Where []answerPlace `json:"where"`
}

// answerPlace is a computer, by the name the Computers page shows, and how
// many answers it gave.
type answerPlace struct {
	Name string `json:"name"`
	Done int    `json:"done"`
}

// add counts an answer by the named computer for the app that asked.
// Questions from Trace Engine's own windows have no app and don't count.
func (a *activity) add(ctx context.Context, by string) {
	g, ok := auth.GrantFrom(ctx)
	if !ok || g.AppName == "" {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	i := slices.IndexFunc(a.apps, func(x appActivity) bool { return x.App == g.AppName })
	if i < 0 {
		if len(a.apps) == maxActive {
			a.apps = a.apps[:maxActive-1] // newest first: the oldest goes
		}
		a.apps = append(a.apps, appActivity{App: g.AppName})
		i = len(a.apps) - 1
	}
	x := a.apps[i]
	x.At = time.Now().UTC()
	x.Where = slices.Clone(x.Where)
	if j := slices.IndexFunc(x.Where, func(p answerPlace) bool { return p.Name == by }); j >= 0 {
		x.Where[j].Done++
	} else {
		x.Where = append(x.Where, answerPlace{Name: by, Done: 1})
	}
	a.apps = slices.Insert(slices.Delete(a.apps, i, i+1), 0, x)
}

// list is every app that asked, the latest first.
func (a *activity) list() []appActivity {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]appActivity{}, a.apps...)
}
