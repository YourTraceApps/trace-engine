//go:build linux || windows

package appwindow

// Modifier bits, as a Mac's events have them.
const (
	flagShift = 1 << 17
	flagCtrl  = 1 << 18
	flagOpt   = 1 << 19
	flagCmd   = 1 << 20
)

// macPlaces is the Mac's code for the key in each place, from X's code 10.
var macPlaces = map[byte]uint16{
	10: 18, 11: 19, 12: 20, 13: 21, 14: 23, 15: 22, 16: 26, 17: 28, 18: 25, 19: 29, 20: 27, 21: 24,
	24: 12, 25: 13, 26: 14, 27: 15, 28: 17, 29: 16, 30: 32, 31: 34, 32: 31, 33: 35, 34: 33, 35: 30,
	38: 0, 39: 1, 40: 2, 41: 3, 42: 5, 43: 4, 44: 38, 45: 40, 46: 37, 47: 41, 48: 39, 49: 50, 51: 42,
	52: 6, 53: 7, 54: 8, 55: 9, 56: 11, 57: 45, 58: 46, 59: 43, 60: 47, 61: 44, 65: 49, 94: 10,
}
