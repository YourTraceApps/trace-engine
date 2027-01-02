package server

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"strings"
	"time"

	"aigate/internal/models"
	"aigate/internal/pool"
)

// ollamaWait bounds each question to Ollama while building a status, so a
// stuck Ollama never holds up a heartbeat.
const ollamaWait = 2 * time.Second

// ollamaStatus is the part of the status this computer sends the other
// members that comes from its own view: the models in memory and
// installed, its memory and whether it has a GPU. The router adds the chat
// requests in flight and the rules' verdict (router.status); the pool node
// adds name and port.
func ollamaStatus(cfg Config, system func() models.System) pool.StatusSource {
	return func(ctx context.Context) pool.Status {
		s := pool.Status{
			MemoryGB: memoryGB(cfg, system),
			Cores:    runtime.NumCPU(),
			GPU:      hasGPU(),
			Loaded:   []string{},
			Models:   []pool.ModelInfo{},
		}
		s.Graphics, s.GraphicsGB = graphics(system())
		s.GPUCores = system().GPUCores
		octx, cancel := context.WithTimeout(ctx, ollamaWait)
		defer cancel()
		if loaded, err := cfg.Ollama.Ps(octx); err == nil {
			for _, l := range loaded {
				s.Loaded = append(s.Loaded, pool.CanonicalModel(l.Name))
			}
		}
		if list, err := cfg.Models.Models(octx); err == nil {
			rooms := roomerOf(cfg)
			for _, m := range list {
				info := pool.ModelInfo{Name: pool.CanonicalModel(m.Name), SizeBytes: m.Size}
				if rooms != nil {
					info.Context = rooms.Room(octx, m.Name, false)
				}
				s.Models = append(s.Models, info)
			}
		}
		if extension.Status != nil {
			extension.Status(cfg, &s)
		}
		return s
	}
}

// memoryGB is this computer's memory in GB: what system reports, or
// cfg.MemoryGB when that is lower. It can only lower it, so a computer never
// claims memory it does not have; with its memory unknown, it is unknown.
func memoryGB(cfg Config, system func() models.System) float64 {
	real := float64(system().MemoryGB)
	if cfg.MemoryGB > 0 && cfg.MemoryGB < real {
		return cfg.MemoryGB
	}
	return real
}

// graphics is the card or chip models run on here, and its own memory.
func graphics(sys models.System) (string, int) {
	if sys.GPUVendor == "" && strings.HasPrefix(sys.Chip, "Apple M") {
		return sys.Chip, 0
	}
	return sys.GPUName, sys.GPUMemoryGB
}

// hardwareLine is what the Computers tab says a computer brings, for
// example "32 GB of memory · Radeon RX 7800 XT (16 GB)". The card's name
// comes from the computer itself, so only plain text of a sensible length
// is passed on.
func hardwareLine(memoryGB float64, card string, cardGB int) string {
	var parts []string
	if memoryGB >= 1 && memoryGB < 1<<20 {
		parts = append(parts, fmt.Sprintf("%.0f GB of memory", memoryGB))
	}
	if plainCard(card) {
		if cardGB > 0 && cardGB < 1<<20 {
			card = fmt.Sprintf("%s (%d GB)", card, cardGB)
		}
		parts = append(parts, card)
	}
	return strings.Join(parts, " · ")
}

// plainCard is whether a card's name is plain text of a sensible length.
func plainCard(card string) bool {
	return card != "" && len(card) <= 80 && strings.IndexFunc(card, func(r rune) bool { return r < ' ' || r > '~' }) < 0
}

// hasGPU reports whether Ollama can use a GPU here: Apple silicon always,
// and elsewhere with a graphics card of its own (models.System) or an
// NVIDIA driver loaded.
func hasGPU() bool {
	if runtime.GOOS == "darwin" {
		return runtime.GOARCH == "arm64"
	}
	if thisSystem().GPUVendor != "" {
		return true
	}
	_, err := os.Stat("/proc/driver/nvidia/version")
	return err == nil
}

// memberHas is whether a computer that is here now has the model.
func memberHas(n *pool.Node, model string) bool {
	if n == nil {
		return false
	}
	for _, ms := range n.Live() {
		if ms.Away {
			continue
		}
		for _, m := range ms.Status.Models {
			if m.Name == pool.CanonicalModel(model) {
				return true
			}
		}
	}
	return false
}
