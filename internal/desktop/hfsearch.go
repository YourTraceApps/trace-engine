package desktop

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// Found is a GGUF model found on Hugging Face. Mirrors the Mac app's
// ModelSearch so both behave the same.
type Found struct {
	Repo      string  `json:"repo"`
	Title     string  `json:"title"`
	Publisher string  `json:"publisher"`
	Downloads int     `json:"downloads"`
	ParamsB   float64 `json:"params_b"`
	ApproxGB  float64 `json:"approx_gb"`
	Trusted   bool    `json:"trusted"`
	Fits      bool    `json:"fits"`
	PullName  string  `json:"pull_name"`
}

// TrustedPublishers are those whose GGUF conversions are widely used.
var TrustedPublishers = []string{"unsloth", "bartowski", "lmstudio-community", "ggml-org"}

var skipWords = []string{"abliterated", "uncensored", "heretic", "nsfw", "erotic", "jailbreak"}

// UseCaseQuery maps a use to its Hugging Face search words.
func UseCaseQuery(use string) string {
	return map[string]string{"chat": "instruct", "coding": "coder", "reasoning": "thinking", "images": "vl"}[use]
}

func fits(paramsB float64, memoryGB int) bool {
	return paramsB > 0 && paramsB*0.6+3 <= float64(memoryGB)*0.75
}

// Search finds GGUF models on Hugging Face, best first. It sends only the
// search words. Trusted publishers only unless everyone is set.
func Search(ctx context.Context, text string, memoryGB int, everyone bool) ([]Found, error) {
	authors := TrustedPublishers
	if everyone {
		authors = []string{""}
	}
	var mu sync.Mutex
	var all []Found
	var firstErr error
	var wg sync.WaitGroup
	for _, a := range authors {
		wg.Add(1)
		go func(author string) {
			defer wg.Done()
			got, err := fetch(ctx, text, author, map[bool]int{true: 40, false: 12}[everyone], memoryGB)
			mu.Lock()
			defer mu.Unlock()
			if err != nil && firstErr == nil {
				firstErr = err
			}
			all = append(all, got...)
		}(a)
	}
	wg.Wait()
	if len(all) == 0 && firstErr != nil {
		return nil, firstErr
	}
	best := map[string]Found{}
	for _, m := range all {
		k := strings.ToLower(m.Title)
		if have, ok := best[k]; ok && have.Downloads >= m.Downloads {
			continue
		}
		best[k] = m
	}
	out := make([]Found, 0, len(best))
	for _, m := range best {
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Fits != out[j].Fits {
			return out[i].Fits
		}
		return out[i].Downloads > out[j].Downloads
	})
	return out, nil
}

func fetch(ctx context.Context, text, author string, limit, memoryGB int) ([]Found, error) {
	q := url.Values{"search": {text}, "filter": {"gguf"}, "sort": {"downloads"}, "direction": {"-1"},
		"limit": {itoa(limit)}, "expand[]": {"gguf", "downloads"}}
	if author != "" {
		q.Set("author", author)
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://huggingface.co/api/models?"+q.Encode(), nil)
	req.Header.Set("User-Agent", "TraceEngine")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, nil
	}
	var rows []struct {
		ID        string `json:"id"`
		Downloads int    `json:"downloads"`
		GGUF      *struct {
			Total        float64 `json:"total"`
			Architecture string  `json:"architecture"`
		} `json:"gguf"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&rows); err != nil {
		return nil, err
	}
	var out []Found
	for _, r := range rows {
		lower := strings.ToLower(r.ID)
		skip := false
		for _, w := range skipWords {
			skip = skip || strings.Contains(lower, w)
		}
		if skip || (r.GGUF != nil && r.GGUF.Architecture == "clip") {
			continue
		}
		f := NewFound(r.ID, r.Downloads, 0, memoryGB)
		if r.GGUF != nil {
			f = NewFound(r.ID, r.Downloads, r.GGUF.Total/1e9, memoryGB)
		}
		out = append(out, f)
	}
	return out, nil
}

// NewFound fills in the derived fields of a search result.
func NewFound(repo string, downloads int, paramsB float64, memoryGB int) Found {
	pub, name, _ := strings.Cut(repo, "/")
	title := name
	for _, suf := range []string{"-GGUF", "_GGUF", "-gguf"} {
		title = strings.TrimSuffix(title, suf)
	}
	trusted := false
	for _, t := range TrustedPublishers {
		trusted = trusted || t == pub
	}
	return Found{Repo: repo, Title: strings.ReplaceAll(title, "_", " "), Publisher: pub, Downloads: downloads,
		ParamsB: paramsB, ApproxGB: paramsB * 0.6, Trusted: trusted, Fits: fits(paramsB, memoryGB),
		PullName: "hf.co/" + repo}
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

var plainName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,127}$`)

// ModelNameFromLink turns a pasted Hugging Face or Ollama link, or a plain
// name, into a name Ollama can download, or "".
func ModelNameFromLink(input string) string {
	s := strings.TrimSpace(input)
	for _, p := range []string{"https://", "http://"} {
		if strings.HasPrefix(strings.ToLower(s), p) {
			s = s[len(p):]
		}
	}
	s = strings.TrimPrefix(s, "www.")
	s = strings.TrimSuffix(s, "/")
	lower := strings.ToLower(s)
	switch {
	case strings.HasPrefix(lower, "huggingface.co/") || strings.HasPrefix(lower, "hf.co/"):
		parts := strings.Split(s, "/")[1:]
		if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
			return ""
		}
		return "hf.co/" + parts[0] + "/" + parts[1]
	case strings.HasPrefix(lower, "ollama.com/"):
		parts := strings.Split(s, "/")[1:]
		if len(parts) > 0 && parts[0] == "library" {
			parts = parts[1:]
		}
		if len(parts) == 0 || parts[0] == "" {
			return ""
		}
		if len(parts) >= 2 {
			return parts[0] + "/" + parts[1]
		}
		return parts[0]
	}
	if plainName.MatchString(s) {
		return s
	}
	return ""
}
