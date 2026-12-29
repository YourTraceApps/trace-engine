//go:build !cgo

package appwindow

import "errors"

type decoder struct{ w, h int }

func newDecoder(int, int) (*decoder, error) {
	return nil, errors.New("This copy of Trace Engine was built without its windows. Install the full download.")
}
func (*decoder) feed([]byte, []byte) (bool, error) { return false, nil }
func (*decoder) stop()                             {}
