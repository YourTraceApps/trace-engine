//go:build (darwin && !cgo) || !(darwin || windows || linux)

package presence

// systemReader on systems without a reading (and on macOS built without cgo):
// idle is unknown, so the computer is treated as in use, and it has no battery.
type systemReader struct{}

func (systemReader) Read() Reading { return Reading{} }
