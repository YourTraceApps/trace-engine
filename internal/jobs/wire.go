package jobs

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"strings"
	"time"
)

// A task or a result travels as a JSON header with its length in front,
// then the bytes of the program and files one after another.

const (
	maxHeader = 4 << 20
	// MaxInput is the most input one piece may have, and the most one
	// program may weigh.
	MaxInput   = 64 << 20
	MaxProgram = 64 << 20
	// MaxTask is the most a task may weigh on the wire.
	MaxTask = MaxInput + MaxProgram + maxHeader + 4
)

var errWire = errors.New("jobs: damaged message")

// Task is a piece as it is given to a computer. Program may be nil when the
// computer is thought to have it already, by Hash.
type Task struct {
	Hash     string
	Program  []byte
	Args     []string
	Input    []File
	MemoryMB int
	Timeout  time.Duration
}

type wireFile struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

type taskHeader struct {
	Hash      string     `json:"hash"`
	Program   int64      `json:"program"`
	Args      []string   `json:"args,omitempty"`
	Files     []wireFile `json:"files,omitempty"`
	MemoryMB  int        `json:"memory_mb"`
	TimeoutMS int64      `json:"timeout_ms"`
}

type resultHeader struct {
	Files  []wireFile `json:"files,omitempty"`
	Stdout string     `json:"stdout,omitempty"`
	Stderr string     `json:"stderr,omitempty"`
	TookMS int64      `json:"took_ms"`
}

// SafeName reports whether name is a plain relative path that stays inside
// a folder on every system: no "..", no drive, no backslash.
func SafeName(name string) bool {
	return len(name) <= 1024 && name != "." && fs.ValidPath(name) && !strings.ContainsAny(name, "\\:\x00")
}

func writeParts(w io.Writer, header any, first []byte, files []File) error {
	h, err := json.Marshal(header)
	if err != nil {
		return err
	}
	if len(h) > maxHeader {
		return errWire
	}
	if err := binary.Write(w, binary.BigEndian, uint32(len(h))); err != nil {
		return err
	}
	if _, err := w.Write(h); err != nil {
		return err
	}
	if _, err := w.Write(first); err != nil {
		return err
	}
	for _, f := range files {
		if _, err := w.Write(f.Data); err != nil {
			return err
		}
	}
	return nil
}

func readHeader(r io.Reader, into any) error {
	var n uint32
	if err := binary.Read(r, binary.BigEndian, &n); err != nil || n > maxHeader {
		return errWire
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		return errWire
	}
	if json.Unmarshal(b, into) != nil {
		return errWire
	}
	return nil
}

func readFiles(r io.Reader, list []wireFile, maxBytes int64) ([]File, error) {
	if len(list) > MaxFiles {
		return nil, errWire
	}
	left := maxBytes
	var out []File
	for _, f := range list {
		if !SafeName(f.Name) || f.Size < 0 || f.Size > left {
			return nil, errWire
		}
		left -= f.Size
		b := make([]byte, f.Size)
		if _, err := io.ReadFull(r, b); err != nil {
			return nil, errWire
		}
		out = append(out, File{Name: f.Name, Data: b})
	}
	return out, nil
}

func sizes(files []File) []wireFile {
	var out []wireFile
	for _, f := range files {
		out = append(out, wireFile{f.Name, int64(len(f.Data))})
	}
	return out
}

// WriteTask writes t to w.
func WriteTask(w io.Writer, t Task) error {
	return writeParts(w, taskHeader{Hash: t.Hash, Program: int64(len(t.Program)), Args: t.Args, Files: sizes(t.Input),
		MemoryMB: t.MemoryMB, TimeoutMS: t.Timeout.Milliseconds()}, t.Program, t.Input)
}

// ReadTask reads a task. A program that does not match its hash is refused.
func ReadTask(r io.Reader) (Task, error) {
	var h taskHeader
	if err := readHeader(r, &h); err != nil {
		return Task{}, err
	}
	if h.Program < 0 || h.Program > MaxProgram || len(h.Hash) != 64 || h.MemoryMB < 0 || h.TimeoutMS < 0 ||
		h.TimeoutMS > MaxTimeout.Milliseconds() {
		return Task{}, errWire
	}
	t := Task{Hash: h.Hash, Args: h.Args, MemoryMB: h.MemoryMB, Timeout: time.Duration(h.TimeoutMS) * time.Millisecond}
	if h.Program > 0 {
		t.Program = make([]byte, h.Program)
		if _, err := io.ReadFull(r, t.Program); err != nil || Hash(t.Program) != h.Hash {
			return Task{}, errWire
		}
	}
	var err error
	t.Input, err = readFiles(r, h.Files, MaxInput)
	return t, err
}

// WriteResult writes res to w.
func WriteResult(w io.Writer, res Result) error {
	return writeParts(w, resultHeader{Files: sizes(res.Output), Stdout: res.Stdout, Stderr: res.Stderr,
		TookMS: res.Took.Milliseconds()}, nil, res.Output)
}

// ReadResult reads a result. File names that would leave their folder are
// refused.
func ReadResult(r io.Reader) (Result, error) {
	var h resultHeader
	if err := readHeader(r, &h); err != nil {
		return Result{}, err
	}
	files, err := readFiles(r, h.Files, MaxOutput)
	if err != nil {
		return Result{}, err
	}
	return Result{Output: files, Stdout: h.Stdout, Stderr: h.Stderr, Took: time.Duration(max(h.TookMS, 0)) * time.Millisecond}, nil
}
