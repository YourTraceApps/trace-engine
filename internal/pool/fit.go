package pool

import "aigate/internal/models"

// A model fits a computer when its size, with FitFactor room for its
// context and working memory and FitOverheadGB for everything else, is
// within the memory the computer's owner lets the others use.
const (
	FitFactor     = 1.2
	FitOverheadGB = 1.0
)

// oldMemberPct is the memory cap assumed for a member that sends no cap of
// its own (one still on the build before rules): the default cap.
const oldMemberPct = 0.75

// AllowedGB is how much memory, in GB, the owner's cap of pct percent lets
// the others use: that share of the computer's memory, whatever graphics
// card it has (the card's memory only helps the router rank computers).
func AllowedGB(sys models.System, pct int) float64 {
	return AllowedOfGB(float64(sys.MemoryGB), pct)
}

// AllowedOfGB is AllowedGB for a memory size given in GB.
func AllowedOfGB(memoryGB float64, pct int) float64 {
	if memoryGB <= 0 || pct <= 0 {
		return 0
	}
	return memoryGB * float64(pct) / 100
}

// Fits reports whether a model of sizeBytes fits in allowedGB.
func Fits(sizeBytes int64, allowedGB float64) bool {
	return float64(sizeBytes)/1e9*FitFactor+FitOverheadGB <= allowedGB
}

// EffectiveAllowedGB is the memory a member lets the others use: what it
// says, or 75% of its memory when it says nothing (a member still on the
// build before rules).
func EffectiveAllowedGB(s Status) float64 {
	if s.AllowedGB > 0 {
		return s.AllowedGB
	}
	return s.MemoryGB * oldMemberPct
}
