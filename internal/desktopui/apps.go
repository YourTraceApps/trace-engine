package desktopui

import (
	"context"
	"errors"

	"aigate/internal/appwindow"
	"aigate/internal/farapps"
)

func (b *Bridge) far() *farapps.Apps {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.farApps == nil {
		b.farApps = farapps.New(b.Client, b.Dir)
	}
	return b.farApps
}

// FarApps is the Apps page. When nothing has changed since seen, it is only
// that number: the list has every app's icon in it.
type FarApps struct {
	Same   bool          `json:"same"`
	View   *farapps.View `json:"view"`
	Shares bool          `json:"shares"`
}

func (b *Bridge) FarApps(seen int) FarApps {
	v := b.far().View()
	if v.Seq == seen {
		return FarApps{Same: true}
	}
	c, cancel := ctx()
	defer cancel()
	on, _ := b.Client.Windows(c)
	return FarApps{View: &v, Shares: on}
}

// LookForApps asks every computer again, in the background.
func (b *Bridge) LookForApps() { b.far().Look() }

func (b *Bridge) ChooseApp(key, computer string) error { return b.far().Choose(key, computer) }

func (b *Bridge) FindApps(typed, computer string) []appwindow.StoreApp {
	return b.far().Find(typed, computer)
}

func (b *Bridge) GetApp(key, computer, app, name string) error {
	return b.far().Get(key, computer, app, name)
}

func (b *Bridge) BringLogins(key string) error { return b.far().Bring(key) }

func (b *Bridge) ShareApps(on bool) error {
	return words(b.do(func(c context.Context) error { return b.Client.SetWindows(c, on) }))
}

// OpenFar opens an app where it runs.
func (b *Bridge) OpenFar(key string) error {
	for _, r := range b.far().View().Rows {
		if r.Key != key {
			continue
		}
		if r.At == "" {
			return farapps.OpenHere(b.Dir, r.Here)
		}
		if b.Start == nil {
			break
		}
		if r.Moved {
			return b.Start("--app", key)
		}
		for _, p := range r.Places {
			if p.ID == r.At {
				return b.Start("--app-on", p.ID, p.Computer, p.App, r.Name)
			}
		}
	}
	return errors.New("That app isn't on the list any more.")
}
