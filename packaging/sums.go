// Package packaging holds files the build scripts and the gateway share.
package packaging

import _ "embed"

// LlamaCppSums is llamacpp.sums: the pinned llama.cpp tag, its commit, and
// the SHA-256 of every asset of that release.
//
//go:embed llamacpp.sums
var LlamaCppSums string

// MagnitudeSums is magnitude.sums: the pinned Magnitude release and the
// SHA-256 and size of its package for each system.
//
//go:embed magnitude.sums
var MagnitudeSums string

// MagnitudeLicense is the licence kept beside the copy Trace Engine installs.
//
//go:embed magnitude-LICENSE
var MagnitudeLicense string
