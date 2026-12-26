package jobs

import (
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"sync"
)

// keepFiles is how many programs a Programs folder keeps.
const keepFiles = 16

// ErrNoProgram means a program is not in the folder.
var ErrNoProgram = errors.New("jobs: program not here")

// Programs keeps programs on disk by their hash, the most recent ones.
type Programs struct {
	Dir string
	mu  sync.Mutex
}

func validHash(h string) bool {
	b, err := hex.DecodeString(h)
	return err == nil && len(b) == 32
}

// Put keeps a program and returns its hash.
func (p *Programs) Put(program []byte) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	h := Hash(program)
	if err := os.MkdirAll(p.Dir, 0o700); err != nil {
		return "", err
	}
	if err := writeWhole(filepath.Join(p.Dir, h), program); err != nil {
		return "", err
	}
	es, err := os.ReadDir(p.Dir)
	if err != nil || len(es) <= keepFiles {
		return h, nil
	}
	age := func(e os.DirEntry) int64 {
		if i, err := e.Info(); err == nil {
			return i.ModTime().UnixNano()
		}
		return 0
	}
	sort.Slice(es, func(i, j int) bool { return age(es[i]) < age(es[j]) })
	for _, e := range es[:len(es)-keepFiles] {
		if e.Name() != h {
			_ = os.Remove(filepath.Join(p.Dir, e.Name()))
		}
	}
	return h, nil
}

// Get returns the program with this hash, checked against it.
func (p *Programs) Get(hash string) ([]byte, error) {
	if !validHash(hash) {
		return nil, ErrNoProgram
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	b, err := os.ReadFile(filepath.Join(p.Dir, hash))
	if err != nil || Hash(b) != hash {
		return nil, ErrNoProgram
	}
	return b, nil
}

// writeWhole writes a file so that it is either all there or not at all.
func writeWhole(name string, data []byte) error {
	tmp := name + ".part"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, name)
}
