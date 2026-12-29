package pool

import (
	"context"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/grandcat/zeroconf"
)

// maxOthers bounds the list of other computers.
const maxOthers = 40

// otherServices are what Macs, PCs and Linux computers commonly announce on
// a local network by themselves. named is whether the announcement's own
// name is the computer's; without it the host name is.
var otherServices = []struct {
	service string
	named   bool
}{
	{"_airplay._tcp", true}, // Macs, and televisions: told apart by model
	{"_smb._tcp", true},
	{"_rfb._tcp", true},
	{"_ssh._tcp", false},
	{"_workstation._tcp", false},
	{"_dosvc._tcp", false}, // Windows
}

// printerServices are what a printer announces. Many also offer _smb, as a
// PC does. A computer can share a printer, so a device is taken for one only
// if it says nothing else a computer would.
var printerServices = []string{"_ipp._tcp", "_printer._tcp", "_pdl-datastream._tcp"}

// Others lists computers heard on the network, by listening for what they
// already announce. Nothing is sent to any of them.
func (m *mdns) Others(ctx context.Context, wait time.Duration) []Other {
	bctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	var mu sync.Mutex
	byHost := map[string]Other{}
	prints, computes := map[string]bool{}, map[string]bool{}
	var wg sync.WaitGroup
	for _, s := range otherServices {
		r, err := zeroconf.NewResolver(nil)
		if err != nil {
			continue
		}
		entries := make(chan *zeroconf.ServiceEntry)
		wg.Add(1)
		go func() {
			defer wg.Done()
			for e := range entries {
				o, ok := otherFrom(e, s.service, s.named)
				if !ok {
					continue
				}
				mu.Lock()
				computes[o.Host] = computes[o.Host] || s.service != "_smb._tcp"
				if old, seen := byHost[o.Host]; (!seen && len(byHost) < maxOthers) || (seen && s.named && old.Name != o.Name) {
					byHost[o.Host] = o
				}
				mu.Unlock()
			}
		}()
		_ = r.Browse(bctx, s.service, mdnsDomain, entries) // it closes entries, whatever happens
	}
	for _, s := range printerServices {
		r, err := zeroconf.NewResolver(nil)
		if err != nil {
			continue
		}
		entries := make(chan *zeroconf.ServiceEntry)
		wg.Add(1)
		go func() {
			defer wg.Done()
			for e := range entries {
				mu.Lock()
				if len(e.AddrIPv4) > 0 && len(prints) < maxOthers {
					prints[pickIPv4(e.AddrIPv4).String()] = true
				}
				mu.Unlock()
			}
		}()
		_ = r.Browse(bctx, s, mdnsDomain, entries)
	}
	<-bctx.Done()
	wg.Wait()
	out := make([]Other, 0, len(byHost))
	for host, o := range byHost {
		if prints[host] && !computes[host] {
			continue
		}
		out = append(out, o)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].Host < out[j].Host
	})
	return out
}

func otherFrom(e *zeroconf.ServiceEntry, service string, named bool) (Other, bool) {
	if len(e.AddrIPv4) == 0 {
		return Other{}, false
	}
	if service == "_airplay._tcp" && !macModel(e.Text) {
		return Other{}, false
	}
	name := strings.TrimSuffix(strings.TrimSuffix(e.HostName, "."), ".local")
	if named {
		name = unescapeDNS(e.Instance)
	}
	name, ok := cleanName(name)
	return Other{Name: name, Host: pickIPv4(e.AddrIPv4).String()}, ok
}

// macModel is whether an AirPlay announcement comes from a Mac.
func macModel(text []string) bool {
	for _, t := range text {
		if v, ok := strings.CutPrefix(t, "model="); ok {
			return strings.Contains(v, "Mac")
		}
	}
	return false
}

// unescapeDNS undoes the escapes a DNS name is written with: \. and \226.
func unescapeDNS(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 >= len(s) {
			b.WriteByte(s[i])
			continue
		}
		if i+3 < len(s) {
			if v, err := strconv.ParseUint(s[i+1:i+4], 10, 8); err == nil {
				b.WriteByte(byte(v))
				i += 3
				continue
			}
		}
		i++
		b.WriteByte(s[i])
	}
	return b.String()
}
