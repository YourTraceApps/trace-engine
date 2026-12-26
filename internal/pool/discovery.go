package pool

import (
	"context"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/grandcat/zeroconf"
)

// Waiting is a computer advertising that it is waiting to join a pool.
// Addr is host:port of its pool listener.
type Waiting struct {
	ID, Name, Addr string
}

// Discovery finds computers waiting to join on the local network.
//
// A node advertises Addr as ":<port>" (it cannot know which of its addresses
// a peer reaches); the implementation fills in the host it is seen at.
type Discovery interface {
	Advertise(ctx context.Context, w Waiting) (stop func(), err error)
	Browse(ctx context.Context, wait time.Duration) ([]Waiting, error)

	// AdvertiseMember announces that this computer is a pool member,
	// reachable at w.Addr (":<port>" as for Advertise). Only w.ID is
	// published, with no name, so a nearby stranger learns nothing; members
	// already know each other's names. BrowseMembers lists what members are
	// announcing, so a member whose address changed can be found again.
	// Nothing heard this way proves who answers: the caller must pin the
	// member's certificate when it connects.
	AdvertiseMember(ctx context.Context, w Waiting) (stop func(), err error)
	BrowseMembers(ctx context.Context, wait time.Duration) ([]Waiting, error)
}

// FakeDiscovery is an in-memory Discovery that several nodes share, so they
// see each other in tests. An advertised address with no host is given
// 127.0.0.1.
type FakeDiscovery struct {
	mu      sync.Mutex
	next    int
	entries map[int]Waiting
	members map[int]Waiting // member adverts, kept apart from join adverts
}

// NewFakeDiscovery returns an empty shared registry.
func NewFakeDiscovery() *FakeDiscovery {
	return &FakeDiscovery{entries: map[int]Waiting{}, members: map[int]Waiting{}}
}

// Advertise adds w until stop is called.
func (f *FakeDiscovery) Advertise(ctx context.Context, w Waiting) (func(), error) {
	return f.advertise(f.entries, w), nil
}

// AdvertiseMember adds a member advert (ID and address only) until stop is
// called.
func (f *FakeDiscovery) AdvertiseMember(ctx context.Context, w Waiting) (func(), error) {
	return f.advertise(f.members, Waiting{ID: w.ID, Addr: w.Addr}), nil
}

func (f *FakeDiscovery) advertise(reg map[int]Waiting, w Waiting) func() {
	if host, port, err := net.SplitHostPort(w.Addr); err == nil && host == "" {
		w.Addr = net.JoinHostPort("127.0.0.1", port)
	}
	f.mu.Lock()
	key := f.next
	f.next++
	reg[key] = w
	f.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			f.mu.Lock()
			delete(reg, key)
			f.mu.Unlock()
		})
	}
}

// Browse returns everything advertised right now, sorted by name. It does
// not wait: the registry is already complete.
func (f *FakeDiscovery) Browse(ctx context.Context, wait time.Duration) ([]Waiting, error) {
	return f.browse(ctx, f.entries)
}

// BrowseMembers returns every member advert right now, sorted by ID.
func (f *FakeDiscovery) BrowseMembers(ctx context.Context, wait time.Duration) ([]Waiting, error) {
	return f.browse(ctx, f.members)
}

func (f *FakeDiscovery) browse(ctx context.Context, reg map[int]Waiting) ([]Waiting, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f.mu.Lock()
	keys := make([]int, 0, len(reg))
	for k := range reg {
		keys = append(keys, k)
	}
	sort.Ints(keys)
	out := make([]Waiting, 0, len(reg))
	for _, k := range keys {
		out = append(out, reg[k])
	}
	f.mu.Unlock()
	// Stable: adverts of one ID stay in the order they were made.
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

const (
	mdnsService       = "_tracejoin._tcp"
	mdnsMemberService = "_tracepool._tcp"
	mdnsDomain        = "local."
)

type mdns struct{ instance string }

// NewMDNS is Discovery over multicast DNS on the local network: service
// _tracejoin._tcp, instance name instance (this computer's pool ID) and TXT
// records id=<ID> and name=<Name>.
func NewMDNS(instance string) Discovery { return &mdns{instance: instance} }

// Advertise publishes w until stop is called. Only the port of w.Addr is
// used; peers see the host the announcement came from.
func (m *mdns) Advertise(ctx context.Context, w Waiting) (func(), error) {
	return m.register(mdnsService, w, []string{"id=" + w.ID, "name=" + txtName(w.Name)})
}

// AdvertiseMember publishes service _tracepool._tcp with TXT id=<ID> only.
func (m *mdns) AdvertiseMember(ctx context.Context, w Waiting) (func(), error) {
	return m.register(mdnsMemberService, w, []string{"id=" + w.ID})
}

func (m *mdns) register(service string, w Waiting, txt []string) (func(), error) {
	_, portStr, err := net.SplitHostPort(w.Addr)
	if err != nil {
		return nil, err
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return nil, fmt.Errorf("pool: bad port in %q", w.Addr)
	}
	srv, err := zeroconf.Register(m.instance, service, mdnsDomain, port, txt, nil)
	if err != nil {
		return nil, err
	}
	var once sync.Once
	return func() { once.Do(srv.Shutdown) }, nil
}

// maxTXTString is the most bytes one DNS TXT string can hold.
const maxTXTString = 255

// txtName cuts name so "name=" + name fits in one TXT string, at a rune
// boundary.
func txtName(name string) string {
	limit := maxTXTString - len("name=")
	if len(name) <= limit {
		return name
	}
	cut := 0
	for cut < len(name) {
		_, size := utf8.DecodeRuneInString(name[cut:])
		if cut+size > limit {
			break
		}
		cut += size
	}
	return name[:cut]
}

// waitingFromTXT reads the ID and name from an advertisement's TXT strings.
// The name is cleaned as any name from the network; an entry with no ID or
// no usable name is skipped.
func waitingFromTXT(text []string) (Waiting, bool) {
	var id, name string
	for _, t := range text {
		switch {
		case strings.HasPrefix(t, "id="):
			id = t[len("id="):]
		case strings.HasPrefix(t, "name="):
			name = t[len("name="):]
		}
	}
	name, ok := cleanName(name)
	if id == "" || !ok {
		return Waiting{}, false
	}
	return Waiting{ID: id, Name: name}, true
}

// Browse listens for wait and returns the computers heard. Entries without an
// IPv4 address are skipped.
func (m *mdns) Browse(ctx context.Context, wait time.Duration) ([]Waiting, error) {
	return browseService(ctx, mdnsService, wait, waitingFromTXT, false)
}

// BrowseMembers listens for wait and returns every (ID, address) heard, each
// with only its ID and address. An ID may appear more than once: anyone on the
// network can advertise any ID, so the first answer must not shadow the real
// one. Callers try each address and pin the certificate.
func (m *mdns) BrowseMembers(ctx context.Context, wait time.Duration) ([]Waiting, error) {
	return browseService(ctx, mdnsMemberService, wait, memberFromTXT, true)
}

// memberFromTXT reads the ID from a member advert's TXT strings.
func memberFromTXT(text []string) (Waiting, bool) {
	for _, t := range text {
		if id, ok := strings.CutPrefix(t, "id="); ok && id != "" {
			return Waiting{ID: id}, true
		}
	}
	return Waiting{}, false
}

// localNets lists the networks this computer is on. A variable so tests can
// stand in for the interfaces.
var localNets = func() []*net.IPNet {
	addrs, _ := net.InterfaceAddrs()
	var out []*net.IPNet
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok {
			out = append(out, n)
		}
	}
	return out
}

// pickIPv4 chooses which of a computer's addresses to use: the first one on
// a subnet this computer is also on, else the first. A computer with several
// addresses (wired and Wi-Fi, a VPN) is reachable on the one we share.
func pickIPv4(ips []net.IP) net.IP { return orderIPv4(ips)[0] }

// orderIPv4 returns ips with those on a subnet this computer is on first,
// each group in its original order.
func orderIPv4(ips []net.IP) []net.IP {
	nets := localNets()
	shared := func(ip net.IP) bool {
		for _, n := range nets {
			if n.Contains(ip) {
				return true
			}
		}
		return false
	}
	out := make([]net.IP, 0, len(ips))
	for _, ip := range ips {
		if shared(ip) {
			out = append(out, ip)
		}
	}
	for _, ip := range ips {
		if !shared(ip) {
			out = append(out, ip)
		}
	}
	return out
}

func browseService(ctx context.Context, service string, wait time.Duration, parse func([]string) (Waiting, bool), every bool) ([]Waiting, error) {
	resolver, err := zeroconf.NewResolver(nil)
	if err != nil {
		return nil, err
	}
	bctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	entries := make(chan *zeroconf.ServiceEntry)
	out := []Waiting{}
	seen := map[string]bool{}
	perID := map[string]int{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for e := range entries {
			if len(e.AddrIPv4) == 0 || e.Port < 1 {
				continue
			}
			w, ok := parse(e.Text)
			if !ok {
				continue
			}
			if !every {
				if seen[w.ID] {
					continue
				}
				seen[w.ID] = true
				w.Addr = net.JoinHostPort(pickIPv4(e.AddrIPv4).String(), strconv.Itoa(e.Port))
				out = append(out, w)
				continue
			}
			for _, ip := range orderIPv4(e.AddrIPv4) {
				w.Addr = net.JoinHostPort(ip.String(), strconv.Itoa(e.Port))
				key := w.ID + "|" + w.Addr
				if seen[key] || perID[w.ID] >= maxPerID || len(out) >= maxAdverts {
					continue
				}
				seen[key] = true
				perID[w.ID]++
				out = append(out, w)
			}
		}
	}()
	if err := resolver.Browse(bctx, service, mdnsDomain, entries); err != nil {
		cancel()
		<-done // zeroconf closes entries when Browse's context ends
		return nil, err
	}
	<-bctx.Done()
	<-done
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}
