package pool

import (
	"fmt"
	"math"
	"time"

	"aigate/internal/models"
)

// Provisional: fitted from measurements of two Linux containers on one
// machine, and to be refit from measurements between real computers.
// Efficiency is how much of a chip's memory bandwidth a model
// server turns into reading weights; RoundTripsPerToken is how many network
// round trips to each helper one token costs.
//
// The round trips Node.RTT measures include a fresh mutual-TLS handshake and
// the heartbeat's own work, so they overstate the network's latency and the
// estimates err low. Refit after the two-Mac run.
const (
	Efficiency         = 0.53
	RoundTripsPerToken = 4
)

// defaultRTT stands in for a helper not yet measured: a typical Wi-Fi hop.
const defaultRTT = 5 * time.Millisecond

// bandwidthOf is the memory bandwidth s reports, or the table's unknown
// value for a member on a build that does not report it.
func bandwidthOf(s Status) float64 {
	if s.BandwidthGBs > 0 {
		return s.BandwidthGBs
	}
	return models.BandwidthGBs(models.System{})
}

// EstimateSingle is the tokens a second a model of size bytes answers at on
// one computer.
func EstimateSingle(size int64, s Status) float64 {
	gb := float64(size) / 1e9
	if gb <= 0 {
		return 0
	}
	return bandwidthOf(s) * Efficiency / gb
}

// EstimateCombined is the tokens a second the plan's computers answer at
// together: each reads its share of the weights, and each helper adds its
// round trips. statuses is by member ID; rtt is the round trip to each
// helper (the host has none).
func EstimateCombined(p Plan, size int64, statuses map[string]Status, rtt map[string]time.Duration) float64 {
	gb := float64(size) / 1e9
	if gb <= 0 || len(p.Parts) == 0 {
		return 0
	}
	var perToken float64
	for i, part := range p.Parts {
		perToken += part.Share * gb / (bandwidthOf(statuses[part.ID]) * Efficiency)
		if i == 0 {
			continue
		}
		d := rtt[part.ID]
		if d <= 0 {
			d = defaultRTT
		}
		perToken += d.Seconds() * RoundTripsPerToken
	}
	if perToken <= 0 {
		return 0
	}
	return 1 / perToken
}

// WordsText is how fast an answer comes, in words: a token is about
// three quarters of a word, and never fewer than one word is claimed.
func WordsText(tokensPerSecond float64) string {
	n := Words(tokensPerSecond)
	if n == 1 {
		return "about 1 word a second"
	}
	return fmt.Sprintf("about %d words a second", n)
}

// Words is tokensPerSecond as whole words a second, at least 1.
func Words(tokensPerSecond float64) int {
	return max(1, int(math.Round(tokensPerSecond*0.75)))
}
