package pool

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"net"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"aigate/internal/store"
)

// Waking a computer that is asleep: each member says the addresses of its
// network cards in its status, the others keep them, and a card that is
// allowed to wake its computer does so when it hears its own address in a
// "magic packet". Whether it is allowed is that computer's own setting.

const (
	// wakeFor is how long a wake is tried before it counts as failed.
	wakeFor = 40 * time.Second
	// wakeAgain is how long after a wake one is started by itself again.
	wakeAgain = 5 * time.Minute
	maxCards  = 4
)

type wakes struct {
	mu    sync.Mutex
	saved map[string][]string  // cards by member ID
	began map[string]time.Time // the last wake by member ID
	asked map[string]time.Time // last looked up on the network
	last  map[string]Status    // what each member last said, kept between runs
}

func wakeKey(id string) string { return "wake." + id }

// notCards are interfaces that belong to programs, not to the computer.
var notCards = regexp.MustCompile(`(?i)^(lo|docker|br-|bridge|veth|virbr|vmnet|utun|tun|tap|awdl|llw|ap\d|anpi|zt|tailscale|wg|vethernet)`)

// thisCards lists the network cards this computer is on a home or office
// network with.
func thisCards() []string {
	ifs, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []string
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 || len(i.HardwareAddr) != 6 || notCards.MatchString(i.Name) || len(out) == maxCards {
			continue
		}
		addrs, _ := i.Addrs()
		if slices.ContainsFunc(addrs, func(a net.Addr) bool {
			p, ok := a.(*net.IPNet)
			return ok && p.IP.To4() != nil && p.IP.IsPrivate()
		}) {
			out = append(out, i.HardwareAddr.String())
		}
	}
	return out
}

func validCards(in []string) []string {
	var out []string
	for _, c := range in {
		if m, err := net.ParseMAC(c); err == nil && len(m) == 6 && m[0]&1 == 0 && !bytes.Equal(m, make([]byte, 6)) && len(out) < maxCards {
			out = append(out, m.String())
		}
	}
	return out
}

func (n *Node) cardsLocked(id string) []string {
	if c, ok := n.wk.saved[id]; ok {
		return c
	}
	var c []string
	if s, err := n.st.Setting(wakeKey(id)); err == nil {
		_ = json.Unmarshal([]byte(s), &c)
	}
	if n.wk.saved == nil {
		n.wk.saved = map[string][]string{}
	}
	n.wk.saved[id] = validCards(c)
	return n.wk.saved[id]
}

// keepCards remembers how to wake member id. One on a build that doesn't
// say is looked up on the network, while it is here.
func (n *Node) keepCards(id string, said []string) {
	said = validCards(said)
	n.wk.mu.Lock()
	defer n.wk.mu.Unlock()
	delete(n.wk.began, id) // it is awake
	have := n.cardsLocked(id)
	if len(said) == 0 {
		if len(have) == 0 {
			n.lookUpLocked(id)
		}
		return
	}
	if !slices.Equal(have, said) {
		n.saveCardsLocked(id, said)
	}
}

// lookUpLocked starts findCard, now and then. A sleeping computer's card
// often still answers this system, so it works for those too.
func (n *Node) lookUpLocked(id string) {
	if time.Since(n.wk.asked[id]) < 20*time.Second {
		return
	}
	if n.wk.asked == nil {
		n.wk.asked = map[string]time.Time{}
	}
	n.wk.asked[id] = time.Now()
	go n.findCard(id)
}

func lastKey(id string) string { return "last." + id }

// lastSaid is what member id brought when it was last heard from, so one
// that is asleep is still shown, and woken for its models, after this
// computer restarts.
func (n *Node) lastSaid(id string) Status {
	n.wk.mu.Lock()
	defer n.wk.mu.Unlock()
	return n.lastLocked(id)
}

func (n *Node) lastLocked(id string) Status {
	if s, ok := n.wk.last[id]; ok {
		return s
	}
	var s Status
	if v, err := n.st.Setting(lastKey(id)); err == nil && v != "" {
		_ = json.Unmarshal([]byte(v), &s)
	}
	if n.wk.last == nil {
		n.wk.last = map[string]Status{}
	}
	n.wk.last[id] = s
	return s
}

func (n *Node) keepLast(id string, st Status) {
	s := Status{ID: id, Name: st.Name, Models: st.Models, MemoryGB: st.MemoryGB, Cores: st.Cores, GPU: st.GPU,
		System: st.System, Graphics: st.Graphics, GraphicsGB: st.GraphicsGB, GPUCores: st.GPUCores,
		FreeDiskGB: math.Round(st.FreeDiskGB/10) * 10} // so small changes aren't written each time
	b, err := json.Marshal(s)
	if err != nil {
		return
	}
	n.wk.mu.Lock()
	defer n.wk.mu.Unlock()
	if old, _ := json.Marshal(n.lastLocked(id)); !bytes.Equal(old, b) && n.st.SetSetting(lastKey(id), string(b)) == nil {
		n.wk.last[id] = s
	}
}

func (n *Node) saveCardsLocked(id string, cards []string) {
	b, _ := json.Marshal(cards)
	if n.st.SetSetting(wakeKey(id), string(b)) == nil {
		n.wk.saved[id] = cards
	}
}

var cardInText = regexp.MustCompile(`(?i)\b([0-9a-f]{1,2}(?::[0-9a-f]{1,2}){5})\b`)

// findCard asks this system which card answers at the member's address.
func (n *Node) findCard(id string) {
	members, err := n.st.Members()
	if err != nil {
		return
	}
	for _, m := range members {
		host, _, err := net.SplitHostPort(m.Addr)
		if m.ID != id || err != nil {
			continue
		}
		var text string
		switch runtime.GOOS {
		case "darwin":
			ctx, done := context.WithTimeout(context.Background(), 3*time.Second)
			b, _ := exec.CommandContext(ctx, "/usr/sbin/arp", "-n", host).Output()
			done()
			text = string(b)
		case "linux":
			b, _ := os.ReadFile("/proc/net/arp")
			for _, l := range strings.Split(string(b), "\n") {
				if f := strings.Fields(l); len(f) > 3 && f[0] == host {
					text = f[3]
				}
			}
		}
		found := cardInText.FindString(text)
		parts := strings.Split(found, ":")
		for i, p := range parts { // a Mac leaves out leading zeros
			if len(p) == 1 {
				parts[i] = "0" + p
			}
		}
		if c := validCards([]string{strings.Join(parts, ":")}); len(c) > 0 {
			n.wk.mu.Lock()
			n.saveCardsLocked(id, c)
			n.wk.mu.Unlock()
		}
	}
}

// Waking says how a wake of member id is going: "", "waking" or "failed".
// Only of use while the member is away.
func (n *Node) Waking(id string) string {
	n.wk.mu.Lock()
	defer n.wk.mu.Unlock()
	switch at, ok := n.wk.began[id]; {
	case !ok:
		return ""
	case time.Since(at) < wakeFor:
		return "waking"
	}
	return "failed"
}

// CanWake reports whether this computer knows how to wake member id.
func (n *Node) CanWake(id string) bool {
	n.wk.mu.Lock()
	defer n.wk.mu.Unlock()
	if len(n.cardsLocked(id)) > 0 {
		return true
	}
	n.lookUpLocked(id)
	return false
}

// Wake starts waking member m, and reports false when this computer has
// never learned how.
func (n *Node) Wake(m store.Member) bool {
	n.wk.mu.Lock()
	cards := n.cardsLocked(m.ID)
	if len(cards) == 0 {
		n.wk.mu.Unlock()
		return false
	}
	if at, ok := n.wk.began[m.ID]; ok && time.Since(at) < wakeFor {
		n.wk.mu.Unlock()
		return true
	}
	if n.wk.began == nil {
		n.wk.began = map[string]time.Time{}
	}
	n.wk.began[m.ID] = time.Now()
	n.wk.mu.Unlock()
	go func() {
		for i := 0; i < int(wakeFor/(2*time.Second)); i++ {
			if n.here(m.ID) {
				return
			}
			sendWake(m.Addr, cards)
			n.Nudge() // hear from it as soon as it is up
			time.Sleep(2 * time.Second)
		}
	}()
	return true
}

// WakeWait wakes m if it is away and waits until it answers, for at most
// max. It does not try one again that lately didn't wake.
func (n *Node) WakeWait(ctx context.Context, m store.Member, max time.Duration) bool {
	if n.here(m.ID) {
		return true
	}
	if !n.wakeSelf(m) {
		return false
	}
	ctx, done := context.WithTimeout(ctx, max)
	defer done()
	t := time.NewTicker(250 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return false
		case <-t.C:
			if n.here(m.ID) {
				return true
			}
		}
	}
}

// WakeSoon wakes m without waiting, so it is there for the next question.
func (n *Node) WakeSoon(m store.Member) { n.wakeSelf(m) }

// wakeSelf is Wake when nobody pressed a button: not again and again.
func (n *Node) wakeSelf(m store.Member) bool {
	if v, err := n.st.Setting("rules.auto_wake"); err != nil || v == "false" {
		return false // the person at this computer turned it off (rules.AutoWake)
	}
	n.wk.mu.Lock()
	at, ok := n.wk.began[m.ID]
	n.wk.mu.Unlock()
	if since := time.Since(at); ok && since >= wakeFor && since < wakeAgain {
		return false
	}
	return n.Wake(m)
}

func (n *Node) here(id string) bool {
	n.hb.mu.Lock()
	defer n.hb.mu.Unlock()
	h, ok := n.hb.live[id]
	return ok && time.Since(h.at) <= AwayAfter
}

// sendWake says each card's address to every network this computer is on,
// and to the member's last address.
func sendWake(addr string, cards []string) {
	c, err := net.ListenPacket("udp4", ":0")
	if err != nil {
		return
	}
	defer c.Close()
	to := []string{"255.255.255.255"}
	if host, _, err := net.SplitHostPort(addr); err == nil && net.ParseIP(host).To4() != nil {
		to = append(to, host)
	}
	if as, err := net.InterfaceAddrs(); err == nil {
		for _, a := range as {
			p, ok := a.(*net.IPNet)
			if !ok || p.IP.To4() == nil || !p.IP.IsPrivate() || len(p.Mask) != 4 {
				continue
			}
			b := slices.Clone(p.IP.To4())
			for i := range b {
				b[i] |= ^p.Mask[i]
			}
			to = append(to, b.String())
		}
	}
	for _, card := range cards {
		m, err := net.ParseMAC(card)
		if err != nil {
			continue
		}
		packet := append(bytes.Repeat([]byte{0xff}, 6), bytes.Repeat(m, 16)...)
		for _, ip := range to {
			for _, port := range []int{9, 7} {
				if a, err := net.ResolveUDPAddr("udp4", net.JoinHostPort(ip, strconv.Itoa(port))); err == nil {
					_, _ = c.WriteTo(packet, a)
				}
			}
		}
	}
}
