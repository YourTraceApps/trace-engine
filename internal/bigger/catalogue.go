// Package bigger runs models too big for this computer's memory, with
// Magnitude: the experts a model uses most stay in memory and the rest are
// read from the disk as they are needed. It is separate from the person's own
// Magnitude, if they have one: its own folder, ports and settings.
//
// Nothing here may reach a person with Magnitude's name in it; logs may name
// it.
package bigger

import (
	"encoding/json"
	"errors"
	"regexp"
	"sort"
	"strings"

	"aigate/internal/pool"
)

// Prefix starts the name apps ask for a bigger model by.
const Prefix = "bigger/"

// MinTokensPerSecond is the slowest estimate offered. People read about 4
// words a second, which is a little over 5 tokens: below it an answer keeps
// its reader waiting.
const MinTokensPerSecond = 5

// atContext is the context the speed is read at, where the estimate has it.
const atContext = 25_000

// speedShare is how much of the program's own estimate people are told, and
// the cut-off judges by. On the one computer measured (M4, 32 GB, other apps
// open) it gave 17 of 41 tokens a second for a model in memory, and 2.5 to 5
// of 7.7 to 10.6 for one read from the disk. A variable for tests.
var speedShare = 0.45

// Model is a bigger model this computer can run or has.
type Model struct {
	// Name is what apps ask for: "bigger/mistral-5-nano-95b".
	Name string `json:"name"`
	// Title is the name shown to people: "Mistral 5 Nano 95B".
	Title          string  `json:"title"`
	SizeBytes      int64   `json:"size_bytes"`
	TokensPerSec   float64 `json:"tokens_per_second"`
	WordsPerSecond int     `json:"words_per_second"`
	License        string  `json:"license"`
	// LicenseURL is set when the licence may limit business use, so the
	// person is asked to read it first.
	LicenseURL string `json:"license_url,omitempty"`
	Installed  bool   `json:"installed"`
	// ID is the exact file, as the program names it. Kept with a downloaded
	// model, so a newer file never changes what Name answers with.
	ID string `json:"id"`
}

// openLicenses allow business use without conditions a small business has to
// weigh. Everything else is flagged.
var openLicenses = map[string]bool{"apache-2.0": true, "mit": true}

var baseName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,80}$`)

type rawModel struct {
	ModelID      string `json:"modelId"`
	StorageBytes int64  `json:"storageBytes"`
	Presentation struct {
		DisplayName string   `json:"displayName"`
		License     string   `json:"license"`
		SourceURLs  []string `json:"sourceUrls"`
	} `json:"presentation"`
	ServingState struct {
		Tag        string `json:"_tag"`
		Assessment struct {
			Tag       string `json:"_tag"`
			Residency struct {
				Performance rawSpeed `json:"performance"`
			} `json:"residency"`
			Performance rawSpeed `json:"performance"`
		} `json:"assessment"`
	} `json:"servingState"`
	Acquisition struct {
		Tag      string `json:"_tag"`
		Progress struct {
			Completed int64 `json:"completedBytes"`
			Total     int64 `json:"totalBytes"`
		} `json:"progress"`
	} `json:"acquisitionState"`
}

type rawSpeed struct {
	Samples []struct {
		Context int     `json:"contextTokens"`
		Speed   float64 `json:"estimatedTokensPerSecond"`
	} `json:"samples"`
}

// speed is what to expect at atContext, else at the nearest context to it.
func (m rawModel) speed() float64 {
	best, away := 0.0, -1
	a := m.ServingState.Assessment
	for _, s := range append(a.Residency.Performance.Samples, a.Performance.Samples...) {
		d := s.Context - atContext
		if d < 0 {
			d = -d
		}
		if away < 0 || d < away {
			best, away = s.Speed, d
		}
	}
	return best * speedShare
}

// parseRecommended reads "models recommend --json" and keeps what this
// feature is for: models that fit with the disk's help, that would not fit
// this computer's memoryGB as Trace Engine's other models do, and that answer
// at a reading pace. Fastest first.
func parseRecommended(raw []byte, memoryGB float64) ([]Model, error) {
	var in struct {
		Models []struct {
			Base  string   `json:"base"`
			Model rawModel `json:"model"`
		} `json:"models"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, errors.New("the model list could not be read")
	}
	out := []Model{}
	for _, e := range in.Models {
		m := e.Model
		tps := m.speed()
		if !baseName.MatchString(e.Base) || m.ModelID == "" || m.StorageBytes <= 0 ||
			m.ServingState.Tag != "Assessed" || m.ServingState.Assessment.Tag != "Fits" ||
			pool.Fits(m.StorageBytes, memoryGB) || tps < MinTokensPerSecond {
			continue
		}
		x := Model{Name: Prefix + e.Base, Title: m.Presentation.DisplayName, SizeBytes: m.StorageBytes,
			TokensPerSec: tps, WordsPerSecond: pool.Words(tps), License: m.Presentation.License, ID: m.ModelID}
		if x.Title == "" {
			x.Title = e.Base
		}
		if !openLicenses[strings.ToLower(x.License)] {
			x.LicenseURL = sourceURL(m.Presentation.SourceURLs)
		}
		out = append(out, x)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].TokensPerSec > out[j].TokensPerSec })
	return out, nil
}

// sourceURL is the first https link, else the program's own source: a flagged
// licence always has somewhere to read about it.
func sourceURL(urls []string) string {
	for _, u := range urls {
		if strings.HasPrefix(u, "https://") {
			return u
		}
	}
	return "https://huggingface.co"
}

// listing is what "models list --json" says about the computer's models.
type listing struct {
	settled bool // hardware measured and every model assessed
	percent float64
	models  map[string]rawModel
}

func parseList(raw []byte) (listing, error) {
	var in struct {
		Initializing bool `json:"initializing"`
		Preparation  struct {
			Assessment struct {
				Complete bool    `json:"complete"`
				Settled  float64 `json:"settledModels"`
				Total    float64 `json:"totalModels"`
			} `json:"assessment"`
			Measurement struct {
				Tag      string `json:"_tag"`
				Progress struct {
					Completed float64 `json:"completed"`
					Total     float64 `json:"total"`
				} `json:"progress"`
			} `json:"measurement"`
		} `json:"preparation"`
		Models []rawModel `json:"models"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return listing{}, errors.New("the model list could not be read")
	}
	l := listing{models: map[string]rawModel{},
		settled: !in.Initializing && in.Preparation.Assessment.Complete && in.Preparation.Measurement.Tag != "Measuring"}
	// Two halves: looking at the models, then timing the hardware.
	if a := in.Preparation.Assessment; a.Total > 0 {
		l.percent = 50 * min(1, a.Settled/a.Total)
	}
	if p := in.Preparation.Measurement; p.Tag == "Measured" {
		l.percent += 50
	} else if p.Progress.Total > 0 {
		l.percent += 50 * min(1, p.Progress.Completed/p.Progress.Total)
	}
	for _, m := range in.Models {
		l.models[m.ModelID] = m
	}
	return l, nil
}
