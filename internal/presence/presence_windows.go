//go:build windows

package presence

import (
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")
	shell32  = windows.NewLazySystemDLL("shell32.dll")

	procGetLastInputInfo             = user32.NewProc("GetLastInputInfo")
	procGetTickCount64               = kernel32.NewProc("GetTickCount64")
	procGetSystemPowerStatus         = kernel32.NewProc("GetSystemPowerStatus")
	procSHQueryUserNotificationState = shell32.NewProc("SHQueryUserNotificationState")
)

type lastInputInfo struct {
	cbSize uint32
	dwTime uint32
}

type systemPowerStatus struct {
	ACLineStatus        byte
	BatteryFlag         byte
	BatteryLifePercent  byte
	SystemStatusFlag    byte
	BatteryLifeTime     uint32
	BatteryFullLifeTime uint32
}

// QUERY_USER_NOTIFICATION_STATE values that mean a full-screen app or a
// presentation is in front.
const (
	qunsBusy               = 2
	qunsRunningD3DFullScrn = 3
	qunsPresentationMode   = 4
)

type systemReader struct{}

func (systemReader) Read() Reading {
	var r Reading

	li := lastInputInfo{cbSize: uint32(unsafe.Sizeof(lastInputInfo{}))}
	if ok, _, _ := procGetLastInputInfo.Call(uintptr(unsafe.Pointer(&li))); ok != 0 {
		now, _, _ := procGetTickCount64.Call()
		// dwTime is a 32-bit tick count; subtracting in 32 bits handles wrap.
		ms := uint32(uint64(now)) - li.dwTime
		r.Idle = time.Duration(ms) * time.Millisecond
		r.IdleKnown = true
	}

	var state int32
	if hr, _, _ := procSHQueryUserNotificationState.Call(uintptr(unsafe.Pointer(&state))); hr == 0 {
		switch state {
		case qunsBusy, qunsRunningD3DFullScrn, qunsPresentationMode:
			r.FullScreen = true
		}
	}

	var ps systemPowerStatus
	if ok, _, _ := procGetSystemPowerStatus.Call(uintptr(unsafe.Pointer(&ps))); ok != 0 {
		r.HasBattery = ps.BatteryFlag != 128 // 128: no system battery
		r.OnBattery = r.HasBattery && ps.ACLineStatus == 0
	}
	return r
}
