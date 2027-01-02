package models

import (
	"context"

	"aigate/internal/ollama"
)

// Rooms are the amounts of room (context, in tokens) a person can choose for
// a model, and the ones Automatic picks from.
var Rooms = []int{TargetContext, 32768, CodingContext}

const (
	// A model, its room and roomOverheadGB for the rest stay within
	// roomShare of the memory it runs in.
	roomShare      = 0.75
	roomOverheadGB = 1.0
	// extraShare is the most of the memory Automatic gives to room above
	// TargetContext: a model sets it aside as soon as it loads.
	extraShare = 0.15
)

// Memory is what this computer runs models in, in GB.
type Memory struct {
	GB float64
	// GPUGB is a graphics card's own memory, 0 when there is none or the
	// graphics share the computer's.
	GPUGB float64
	// Limit is the most, in GB, a model of size bytes may use because other
	// computers send it questions; 0 or nil for no limit.
	Limit func(size int64) float64
}

// Option is an amount of room and whether it probably fits this computer.
type Option struct {
	Tokens int  `json:"tokens"`
	Fits   bool `json:"fits"`
}

// RoomInfo is what a model's setting shows.
type RoomInfo struct {
	// Tokens is the room it has now, and Automatic what it gets by itself.
	Tokens    int
	Automatic int
	// Chosen is the person's choice, 0 for Automatic.
	Chosen  int
	Options []Option
}

// budget is the memory a model may use: the graphics card's when the model
// fits there with the usual room, so more room never pushes it off the card.
func budget(mem Memory, sizeGB, perToken float64) float64 {
	if card := mem.GPUGB * roomShare; card > 0 && needGB(sizeGB, perToken, TargetContext) <= card {
		return card
	}
	return mem.GB * roomShare
}

func needGB(sizeGB, perToken float64, tokens int) float64 {
	return sizeGB + perToken*float64(tokens)/1e9 + roomOverheadGB
}

// automatic is the most of Rooms that fits comfortably, TargetContext at least.
func automatic(mem Memory, size int64, perToken float64) int {
	best := TargetContext
	if perToken <= 0 || mem.GB <= 0 {
		return best
	}
	sizeGB := float64(size) / 1e9
	most := budget(mem, sizeGB, perToken)
	whole := most / roomShare
	if mem.Limit != nil {
		if l := mem.Limit(size); l > 0 {
			most = min(most, l)
		}
	}
	for _, n := range Rooms {
		extra := perToken * float64(n-TargetContext) / 1e9
		if n > best && needGB(sizeGB, perToken, n) <= most && extra <= whole*extraShare {
			best = n
		}
	}
	return best
}

// details asks Ollama about a model once. A failure is not kept: what Ollama
// said before is used, or it is asked once more.
func (m *Manager) details(ctx context.Context, x ollama.Model) ollama.Details {
	m.mu.Lock()
	d, ok := m.shown[x.Name]
	m.mu.Unlock()
	if ok {
		return d
	}
	show := func() (ollama.Details, error) {
		sctx, cancel := context.WithTimeout(ctx, ollama.DefaultTimeout)
		defer cancel()
		return m.c.Show(sctx, x.Name)
	}
	d, err := show()
	if err != nil {
		m.mu.Lock()
		was, known := m.was[x.Name]
		m.mu.Unlock()
		if known {
			return was
		}
		if d, err = show(); err != nil {
			return ollama.Details{ContextLength: x.ContextLength}
		}
	}
	if d.ContextLength == 0 {
		d.ContextLength = x.ContextLength
	}
	m.mu.Lock()
	m.shown[x.Name] = d
	m.mu.Unlock()
	return d
}

func capped(n, most int) int {
	if most > 0 && most < n {
		return most
	}
	return n
}

// target is the room to give x, and whether that is the person's own choice,
// to be kept to exactly. A choice holds for every app; otherwise an app gets
// at least least.
func (m *Manager) target(ctx context.Context, x ollama.Model, least int) (n int, exact bool) {
	d := m.details(ctx, x)
	if m.Chosen != nil {
		if c := m.Chosen(x.Name); c > 0 {
			return capped(c, d.ContextLength), true
		}
	}
	n = m.Target
	if m.Memory != nil {
		n = max(n, automatic(m.Memory(), x.Size, d.BytesPerToken))
	}
	return capped(max(n, least), d.ContextLength), false
}

// Room is how many tokens an app has with model here, 0 if that isn't known.
// coding is for coding tools, which get more.
func (m *Manager) Room(ctx context.Context, model string, coding bool) int {
	x, found, err := m.find(ctx, model)
	if err != nil || !found {
		return 0
	}
	least := 0
	if coding {
		least = CodingContext
	}
	n, exact := m.target(ctx, x, least)
	if !exact {
		// Ollama may give it more by itself.
		m.mu.Lock()
		n = max(n, m.got[checkKey(x.Name, n, false)])
		m.mu.Unlock()
	}
	return n
}

// RoomInfo describes model's room and the choices for it.
func (m *Manager) RoomInfo(ctx context.Context, model string) (RoomInfo, bool) {
	x, found, err := m.find(ctx, model)
	if err != nil || !found {
		return RoomInfo{}, false
	}
	d := m.details(ctx, x)
	var mem Memory
	if m.Memory != nil {
		mem = m.Memory()
	}
	out := RoomInfo{Tokens: m.Room(ctx, model, false),
		Automatic: capped(max(m.Target, automatic(mem, x.Size, d.BytesPerToken)), d.ContextLength)}
	if m.Chosen != nil {
		out.Chosen = m.Chosen(x.Name)
	}
	sizeGB := float64(x.Size) / 1e9
	add := func(n int) {
		// What isn't known is not warned about.
		fits := d.BytesPerToken <= 0 || mem.GB <= 0 || needGB(sizeGB, d.BytesPerToken, n) <= budget(mem, sizeGB, d.BytesPerToken)
		out.Options = append(out.Options, Option{Tokens: n, Fits: fits})
	}
	for _, n := range Rooms {
		if d.ContextLength == 0 || n < d.ContextLength {
			add(n)
		}
	}
	if d.ContextLength > 0 {
		add(d.ContextLength)
	}
	return out, true
}
