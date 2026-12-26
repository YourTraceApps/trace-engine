//go:build darwin && cgo

package presence

/*
#cgo LDFLAGS: -framework CoreGraphics -framework CoreFoundation -framework IOKit
#include <CoreGraphics/CoreGraphics.h>
#include <CoreFoundation/CoreFoundation.h>
#include <IOKit/ps/IOPowerSources.h>
#include <IOKit/ps/IOPSKeys.h>

// Seconds since the last keyboard, pointer or other input in this session.
static double presenceIdleSeconds(void) {
	return CGEventSourceSecondsSinceLastEventType(
		kCGEventSourceStateCombinedSessionState, kCGAnyInputEventType);
}

static int dictInt(CFDictionaryRef d, CFStringRef key, long long *out) {
	CFNumberRef n = (CFNumberRef)CFDictionaryGetValue(d, key);
	if (n == NULL || CFGetTypeID(n) != CFNumberGetTypeID()) return 0;
	return CFNumberGetValue(n, kCFNumberLongLongType, out) ? 1 : 0;
}

// Full screen: the front-most normal window (layer 0, front to back order)
// names the front app; it is full screen when one of that app's on-screen
// layer-0 windows covers a whole display. Window bounds, layer and owner PID
// need no screen-recording permission (only window names do).
static int presenceFullScreen(void) {
	CFArrayRef list = CGWindowListCopyWindowInfo(
		kCGWindowListOptionOnScreenOnly | kCGWindowListExcludeDesktopElements,
		kCGNullWindowID);
	if (list == NULL) return 0;

	CGDirectDisplayID displays[16];
	uint32_t nd = 0;
	if (CGGetActiveDisplayList(16, displays, &nd) != kCGErrorSuccess) nd = 0;

	long long frontPID = -1;
	int full = 0;
	CFIndex n = CFArrayGetCount(list);
	for (CFIndex i = 0; i < n && !full; i++) {
		CFDictionaryRef w = (CFDictionaryRef)CFArrayGetValueAtIndex(list, i);
		long long layer = -1, pid = -1;
		if (!dictInt(w, kCGWindowLayer, &layer) || layer != 0) continue;
		if (!dictInt(w, kCGWindowOwnerPID, &pid)) continue;
		CFNumberRef alpha = (CFNumberRef)CFDictionaryGetValue(w, kCGWindowAlpha);
		double a = 1;
		if (alpha != NULL) CFNumberGetValue(alpha, kCFNumberDoubleType, &a);
		if (a <= 0) continue;
		if (frontPID < 0) frontPID = pid;
		if (pid != frontPID) continue;

		CFDictionaryRef bd = (CFDictionaryRef)CFDictionaryGetValue(w, kCGWindowBounds);
		CGRect r;
		if (bd == NULL || !CGRectMakeWithDictionaryRepresentation(bd, &r)) continue;
		for (uint32_t d = 0; d < nd; d++) {
			if (CGRectContainsRect(r, CGDisplayBounds(displays[d]))) { full = 1; break; }
		}
	}
	CFRelease(list);
	return full;
}

// Power: *onBattery when the providing source is the battery; *hasBattery
// when an internal battery is among the power sources.
static void presencePower(int *onBattery, int *hasBattery) {
	*onBattery = 0;
	*hasBattery = 0;
	CFTypeRef info = IOPSCopyPowerSourcesInfo();
	if (info == NULL) return;
	CFStringRef src = IOPSGetProvidingPowerSourceType(info);
	if (src != NULL && CFStringCompare(src, CFSTR(kIOPSBatteryPowerValue), 0) == kCFCompareEqualTo) {
		*onBattery = 1;
	}
	CFArrayRef list = IOPSCopyPowerSourcesList(info);
	if (list != NULL) {
		CFIndex n = CFArrayGetCount(list);
		for (CFIndex i = 0; i < n; i++) {
			CFDictionaryRef d = IOPSGetPowerSourceDescription(info, CFArrayGetValueAtIndex(list, i));
			if (d == NULL) continue;
			CFStringRef t = (CFStringRef)CFDictionaryGetValue(d, CFSTR(kIOPSTypeKey));
			if (t != NULL && CFStringCompare(t, CFSTR(kIOPSInternalBatteryType), 0) == kCFCompareEqualTo) {
				*hasBattery = 1;
				break;
			}
		}
		CFRelease(list);
	}
	CFRelease(info);
}
*/
import "C"

import (
	"math"
	"time"
)

type systemReader struct{}

func (systemReader) Read() Reading {
	var r Reading
	if s := float64(C.presenceIdleSeconds()); s >= 0 && !math.IsNaN(s) && !math.IsInf(s, 0) {
		r.Idle = time.Duration(s * float64(time.Second))
		r.IdleKnown = true
	}
	r.FullScreen = C.presenceFullScreen() != 0
	var onBat, hasBat C.int
	C.presencePower(&onBat, &hasBat)
	r.HasBattery = hasBat != 0
	r.OnBattery = onBat != 0 && r.HasBattery
	return r
}
