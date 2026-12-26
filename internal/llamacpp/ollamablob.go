package llamacpp

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// ErrNoModelFile is returned when a model's file is not on this computer.
var ErrNoModelFile = errors.New("this model's file is not on this computer")

// errUnreadable is returned when the model's details are there but cannot
// be read; the underlying error names folders, so it is not passed on.
var errUnreadable = errors.New("could not read this model's details")

const modelMediaType = "application/vnd.ollama.image.model"

// maxManifestBytes caps a manifest read; real ones are about 1 KB.
const maxManifestBytes = 1 << 20

// OllamaBlob returns the model file Ollama downloaded for name, so llama.cpp
// reads the same file and nothing is downloaded twice. It reads the
// manifest at modelsDir/manifests/registry.ollama.ai/library/<model>/<tag>
// (registry.ollama.ai/<namespace>/<model>/<tag> for "namespace/model", or
// the full host path for names such as "hf.co/org/repo:tag"), takes the
// layer with the model media type, and returns modelsDir/blobs/sha256-<hex>.
// The tag defaults to "latest".
func OllamaBlob(modelsDir, name string) (string, error) {
	rel, err := manifestPath(name)
	if err != nil {
		return "", err
	}
	f, err := os.Open(filepath.Join(modelsDir, "manifests", rel))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", ErrNoModelFile
		}
		return "", errUnreadable
	}
	defer f.Close()
	var m struct {
		Layers []struct {
			MediaType string `json:"mediaType"`
			Digest    string `json:"digest"`
		} `json:"layers"`
	}
	if err := json.NewDecoder(&limited{f, maxManifestBytes}).Decode(&m); err != nil {
		return "", errUnreadable
	}
	for _, l := range m.Layers {
		if l.MediaType != modelMediaType {
			continue
		}
		hex, ok := strings.CutPrefix(l.Digest, "sha256:")
		if !ok || len(hex) != 64 || !isHex(hex) {
			return "", errors.New("the model's details name a file in an unknown form")
		}
		p := filepath.Join(modelsDir, "blobs", "sha256-"+strings.ToLower(hex))
		if st, err := os.Stat(p); err != nil || !st.Mode().IsRegular() {
			return "", ErrNoModelFile
		}
		return p, nil
	}
	return "", ErrNoModelFile
}

// manifestPath turns a model name into its manifest's path under
// manifests/, refusing anything that could leave that folder.
func manifestPath(name string) (string, error) {
	bad := errors.New("not a model name")
	if name == "" || strings.ContainsAny(name, `\ `) || strings.ContainsRune(name, 0) {
		return "", bad
	}
	repo, tag := name, "latest"
	if i := strings.LastIndex(name, ":"); i > strings.LastIndex(name, "/") {
		repo, tag = name[:i], name[i+1:]
	}
	parts := strings.Split(repo, "/")
	for _, p := range append(parts, tag) {
		if p == "" || p == "." || p == ".." || strings.Contains(p, ":") {
			return "", bad
		}
	}
	switch {
	case len(parts) >= 2 && strings.Contains(parts[0], "."):
		// A full host path, such as hf.co/org/repo.
	case len(parts) == 1:
		parts = append([]string{"registry.ollama.ai", "library"}, parts...)
	case len(parts) == 2:
		parts = append([]string{"registry.ollama.ai"}, parts...)
	default:
		return "", bad
	}
	return filepath.Join(append(parts, tag)...), nil
}

// limited is an io.LimitReader that errors past its limit instead of
// stopping quietly.
type limited struct {
	f io.Reader
	n int64
}

func (l *limited) Read(p []byte) (int, error) {
	if l.n <= 0 {
		return 0, errors.New("the model's details are too large")
	}
	if int64(len(p)) > l.n {
		p = p[:l.n]
	}
	n, err := l.f.Read(p)
	l.n -= int64(n)
	return n, err
}
