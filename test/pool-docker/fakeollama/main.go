// Command fakeollama is a stand-in for Ollama in the Docker tests. It answers
// the routes the gateway calls, with one tiny model, and every chat answer
// says which computer gave it: "answered by {hostname}".
//
// SLOW=1 makes each of the answer's ten chunks take 500 ms, so a streamed
// answer lasts about five seconds. A request whose text contains "[slow]" is
// slowed the same way, so a test can slow one request without a restart.
// MODELS lists the installed models, comma separated (default "tiny:1b"; an
// empty value means none). POST /api/pull of a model that is not installed
// streams Ollama-style progress for two seconds, then installs it, so it
// appears in /api/tags. MODEL_GB sets the size every model reports, in GB
// (default 1 GiB). FAKEOLLAMA_LISTEN changes the address (default
// 127.0.0.1:11434).
//
// Models in an Ollama-style models folder (OLLAMA_MODELS, as Ollama reads
// it) are listed too, by their manifest's name (registry.ollama.ai/library/
// <model>/<tag> is "<model>:<tag>") and their model file's real size, when
// that file is there. combine2.sh uses this for a real model that llama.cpp
// loads from the same folder. Asking fakeollama itself to answer with one
// still gives "answered by {hostname}".
package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	chunks    = 10
	perChunk  = 500 * time.Millisecond
	pullTime  = 2 * time.Second
	pullSteps = 4
)

var (
	mu        sync.Mutex
	installed []string        // in install order
	loaded    map[string]bool // models in memory
	sizeBytes int64           = 1 << 30
	sizes                     = map[string]int64{} // models from the models folder: their file's size
)

// fromModelsFolder installs the models in dir's library manifests whose
// model file is there.
func fromModelsFolder(dir string) {
	lib := filepath.Join(dir, "manifests", "registry.ollama.ai", "library")
	repos, _ := os.ReadDir(lib)
	for _, r := range repos {
		tags, _ := os.ReadDir(filepath.Join(lib, r.Name()))
		for _, t := range tags {
			b, err := os.ReadFile(filepath.Join(lib, r.Name(), t.Name()))
			if err != nil {
				continue
			}
			var m struct {
				Layers []struct{ MediaType, Digest string } `json:"layers"`
			}
			if json.Unmarshal(b, &m) != nil {
				continue
			}
			for _, l := range m.Layers {
				if l.MediaType != "application/vnd.ollama.image.model" {
					continue
				}
				st, err := os.Stat(filepath.Join(dir, "blobs", strings.Replace(l.Digest, ":", "-", 1)))
				if err != nil || !st.Mode().IsRegular() {
					continue
				}
				name := r.Name() + ":" + t.Name()
				sizes[name] = st.Size()
				install(name)
				log.Printf("model %s from the models folder, %d bytes", name, st.Size())
			}
		}
	}
}

func has(name string) bool {
	mu.Lock()
	defer mu.Unlock()
	for _, m := range installed {
		if m == name {
			return true
		}
	}
	return false
}

func install(name string) {
	mu.Lock()
	defer mu.Unlock()
	for _, m := range installed {
		if m == name {
			return
		}
	}
	installed = append(installed, name)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func model(modelName string) map[string]any {
	size := sizeBytes
	if n, ok := sizes[modelName]; ok {
		size = n
	}
	return map[string]any{
		"name": modelName, "model": modelName, "size": size,
		"capabilities": []string{"completion"},
		"details":      map[string]any{"context_length": 131072},
	}
}

type chatRequest struct {
	Model         string `json:"model"`
	Stream        bool   `json:"stream"`
	StreamOptions struct {
		IncludeUsage bool `json:"include_usage"`
	} `json:"stream_options"`
	Messages []struct {
		Content any `json:"content"`
	} `json:"messages"`
}

func (c chatRequest) slow() bool {
	if os.Getenv("SLOW") == "1" {
		return true
	}
	for _, m := range c.Messages {
		if s, ok := m.Content.(string); ok && strings.Contains(s, "[slow]") {
			return true
		}
	}
	return false
}

func chat(w http.ResponseWriter, r *http.Request) {
	var in chatRequest
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		writeJSON(w, map[string]any{"error": map[string]string{"message": "bad json"}})
		return
	}
	modelName := in.Model
	if !has(modelName) {
		w.WriteHeader(http.StatusNotFound)
		writeJSON(w, map[string]any{"error": map[string]string{"message": "model '" + in.Model + "' not found"}})
		return
	}
	host, _ := os.Hostname()
	text := "answered by " + host
	usage := map[string]int{"prompt_tokens": 5, "completion_tokens": 5, "total_tokens": 10}
	id := fmt.Sprintf("chatcmpl-%d", time.Now().UnixNano())
	created := time.Now().Unix()
	base := func(choices any) map[string]any {
		return map[string]any{"id": id, "object": "chat.completion.chunk", "created": created, "model": modelName, "choices": choices}
	}
	if !in.Stream {
		writeJSON(w, map[string]any{
			"id": id, "object": "chat.completion", "created": created, "model": modelName,
			"choices": []any{map[string]any{"index": 0, "finish_reason": "stop",
				"message": map[string]string{"role": "assistant", "content": text}}},
			"usage": usage,
		})
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	flush := func() { _ = http.NewResponseController(w).Flush() }
	send := func(v any) {
		b, _ := json.Marshal(v)
		fmt.Fprintf(w, "data: %s\n\n", b)
		flush()
	}
	w.WriteHeader(http.StatusOK)
	flush()
	slow := in.slow()
	for i := 0; i < chunks; i++ {
		content := ""
		if i == 0 {
			content = text // the first chunk says who answered
		}
		delta := map[string]string{"content": content}
		if i == 0 {
			delta["role"] = "assistant"
		}
		send(base([]any{map[string]any{"index": 0, "delta": delta, "finish_reason": nil}}))
		if slow {
			select {
			case <-time.After(perChunk):
			case <-r.Context().Done():
				return
			}
		}
	}
	send(base([]any{map[string]any{"index": 0, "delta": map[string]string{}, "finish_reason": "stop"}}))
	if in.StreamOptions.IncludeUsage {
		u := base([]any{})
		u["usage"] = usage
		send(u)
	}
	fmt.Fprint(w, "data: [DONE]\n\n")
	flush()
}

// pull streams progress lines like Ollama's and installs the model at the
// end. A pull that is cancelled installs nothing.
func pull(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Model string `json:"model"`
		Name  string `json:"name"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	name := in.Model
	if name == "" {
		name = in.Name
	}
	if name == "" {
		w.WriteHeader(http.StatusBadRequest)
		writeJSON(w, map[string]string{"error": "model is required"})
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	flush := func() { _ = http.NewResponseController(w).Flush() }
	send := func(v any) {
		b, _ := json.Marshal(v)
		fmt.Fprintf(w, "%s\n", b)
		flush()
	}
	w.WriteHeader(http.StatusOK)
	send(map[string]any{"status": "pulling manifest"})
	if !has(name) {
		short := fmt.Sprintf("%012x", []byte(name))
		if len(short) > 12 {
			short = short[:12]
		}
		digest := "sha256:" + short
		for i := 1; i <= pullSteps; i++ {
			select {
			case <-time.After(pullTime / pullSteps):
			case <-r.Context().Done():
				return
			}
			send(map[string]any{"status": "pulling " + short, "digest": digest,
				"total": sizeBytes, "completed": sizeBytes * int64(i) / pullSteps})
		}
		send(map[string]any{"status": "verifying sha256 digest"})
		send(map[string]any{"status": "writing manifest"})
		install(name)
	}
	send(map[string]any{"status": "success"})
}

func main() {
	if gb := os.Getenv("MODEL_GB"); gb != "" {
		f, err := strconv.ParseFloat(gb, 64)
		if err != nil || f <= 0 {
			log.Fatalf("MODEL_GB %q is not a positive number", gb)
		}
		sizeBytes = int64(f * 1e9)
	}
	loaded = map[string]bool{}
	list, set := os.LookupEnv("MODELS")
	if !set {
		list = "tiny:1b"
	}
	for _, m := range strings.Split(list, ",") {
		if m = strings.TrimSpace(m); m != "" {
			install(m)
		}
	}
	if dir := os.Getenv("OLLAMA_MODELS"); dir != "" {
		fromModelsFolder(dir)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/version", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]string{"version": "0.40.16"})
	})
	mux.HandleFunc("GET /api/tags", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		list := []any{}
		for _, m := range installed {
			list = append(list, model(m))
		}
		mu.Unlock()
		writeJSON(w, map[string]any{"models": list})
	})
	mux.HandleFunc("GET /api/ps", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		list := []any{}
		for _, m := range installed {
			if loaded[m] {
				list = append(list, map[string]any{"name": m, "model": m, "context_length": 131072})
			}
		}
		writeJSON(w, map[string]any{"models": list})
	})
	// Loading a model (an empty prompt) keeps it in memory.
	mux.HandleFunc("POST /api/generate", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		if !has(in.Model) {
			w.WriteHeader(http.StatusNotFound)
			writeJSON(w, map[string]string{"error": "model '" + in.Model + "' not found"})
			return
		}
		mu.Lock()
		loaded[in.Model] = true
		mu.Unlock()
		writeJSON(w, map[string]any{"model": in.Model, "done": true})
	})
	mux.HandleFunc("POST /api/pull", pull)
	mux.HandleFunc("POST /v1/chat/completions", chat)

	addr := os.Getenv("FAKEOLLAMA_LISTEN")
	if addr == "" {
		addr = "127.0.0.1:11434"
	}
	log.Printf("fakeollama on %s", addr)
	log.Fatal(http.ListenAndServe(addr, mux))
}
