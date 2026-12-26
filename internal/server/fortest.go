package server

import "time"

// SetStatusCacheForTest sets how long gateways made after it reuse their
// own status, for the tests of an extension, which live outside this
// package. Call it before New, never while gateways are running.
func SetStatusCacheForTest(d time.Duration) { statusCacheFor = d }
