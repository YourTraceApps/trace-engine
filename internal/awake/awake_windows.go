package awake

import (
	"runtime"

	"golang.org/x/sys/windows"
)

const (
	esSystemRequired = 0x00000001
	esContinuous     = 0x80000000
)

var procSetThreadExecutionState = windows.NewLazySystemDLL("kernel32.dll").NewProc("SetThreadExecutionState")

// hold keeps one thread that says the system is needed: Windows forgets it
// when that thread ends.
func hold() func() {
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		_, _, _ = procSetThreadExecutionState.Call(esContinuous | esSystemRequired)
		<-stop
		_, _, _ = procSetThreadExecutionState.Call(esContinuous)
	}()
	return func() { close(stop); <-done }
}
