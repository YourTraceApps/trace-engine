package server

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tidwall/gjson"

	"aigate/internal/auth"
	"aigate/internal/pool"
)

// maxRecent is how many questions are held, and maxQuestion how much of
// each.
const (
	maxRecent   = 50
	maxQuestion = 2000
)

// activity is what apps asked this computer lately. The questions are only
// ever in memory: closing Trace Engine forgets them, and the owner can clear
// them sooner. That an answer was given, and by which computer, is kept.
type activity struct {
	mu     sync.Mutex
	recent []recentRequest
	next   int
	// keep saves that an answer was given, without the question.
	keep func(app, by string, at time.Time)
}

// appActivity is the answers an app got, by computer.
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

// recentRequest is one question, for this computer's owner to see.
type recentRequest struct {
	ID       int       `json:"id"`
	App      string    `json:"app"`
	At       time.Time `json:"at"`
	Model    string    `json:"model"`
	Question string    `json:"question"`
	By       string    `json:"by"`
	// Times counts the same question asked again in a row, as coding tools
	// do for each step they take.
	Times int `json:"times"`
	// Hidden is set for a phone's question: the phone may be someone
	// else's, so only that it asked is shown.
	Hidden bool `json:"hidden,omitempty"`
}

// byOnline stands in for a computer when an online model answered.
const byOnline = "Online"

type questionKey struct{}

type question struct{ model, text string }

// withQuestion notes what a request asks, for the activity list.
func withQuestion(r *http.Request, body []byte, model string) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), questionKey{}, question{ownName(model), lastQuestion(body)}))
}

// ownName is a model's name without the ending of the copy made to give it
// more context.
func ownName(model string) string {
	name, _, _ := strings.Cut(model, "-te-ctx")
	return name
}

// lastQuestion is the last thing the person said in a chat, messages or
// responses request, without its pictures and files.
func lastQuestion(body []byte) string {
	list := gjson.GetBytes(body, "messages")
	if !list.Exists() {
		list = gjson.GetBytes(body, "input")
	}
	if list.Type == gjson.String {
		return shorten(list.Str)
	}
	all := list.Array()
	for i := len(all) - 1; i >= 0; i-- {
		if all[i].Get("role").Str != "user" {
			continue
		}
		c := all[i].Get("content")
		text := c.Str
		if c.IsArray() {
			var parts []string
			for _, p := range c.Array() {
				if t := strings.TrimSpace(p.Get("text").Str); t != "" {
					parts = append(parts, t)
				}
			}
			text = strings.Join(parts, "\n")
		}
		if strings.TrimSpace(text) != "" {
			return shorten(text)
		}
	}
	return ""
}

func shorten(s string) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > maxQuestion {
		return string(r[:maxQuestion]) + "…"
	}
	return s
}

// add counts an answer by the named computer for the app or phone that
// asked. Questions from Trace Engine's own windows have neither.
func (a *activity) add(ctx context.Context, by string) {
	q, _ := ctx.Value(questionKey{}).(question)
	now := time.Now().UTC()
	req := recentRequest{At: now, Model: q.model, Question: q.text, By: by, Times: 1}
	if g, ok := auth.GrantFrom(ctx); ok && g.AppName != "" {
		req.App = g.AppName
	} else if p, ok := pool.PhoneFrom(ctx); ok {
		req.App, req.Question, req.Hidden = "Trace Chat · "+p.Name, "", true
	} else {
		return
	}
	if a.keep != nil {
		a.keep(req.App, by, now)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.remember(req)
}

// remember puts a question at the top of the recent ones.
func (a *activity) remember(req recentRequest) {
	if len(a.recent) > 0 {
		l := &a.recent[0]
		if l.App == req.App && l.Question == req.Question && l.By == req.By && l.Model == req.Model && l.Hidden == req.Hidden {
			l.At = req.At
			l.Times++
			return
		}
	}
	a.next++
	req.ID = a.next
	a.recent = slices.Insert(a.recent, 0, req)
	if len(a.recent) > maxRecent {
		a.recent = a.recent[:maxRecent]
	}
}

// requests is the recent questions, the latest first.
func (a *activity) requests() []recentRequest {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]recentRequest{}, a.recent...)
}

// forget drops the recent questions.
func (a *activity) forget() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.recent = nil
}
