package jobs

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"io"
	"sync"
)

//go:generate sh -c "GOOS=wasip1 GOARCH=wasm go build -trimpath -buildvcs=false -ldflags='-s -w' -o ready.wasm ./ready && gzip -9nf ready.wasm"

//go:embed ready.wasm.gz
var readyGz []byte

var readyProgram = sync.OnceValues(func() ([]byte, error) {
	r, err := gzip.NewReader(bytes.NewReader(readyGz))
	if err != nil {
		return nil, err
	}
	return io.ReadAll(r)
})

// Ready is a job that comes with Trace Engine: its program, and the
// arguments that program gets. ok is false when there is none by that name.
func Ready(name string) (program []byte, args []string, ok bool) {
	switch name {
	case "photos":
		args = []string{"photos", "{in}", "{out}"}
	case "try":
		args = []string{"try", "{in}"}
	default:
		return nil, nil, false
	}
	program, err := readyProgram()
	return program, args, err == nil
}
