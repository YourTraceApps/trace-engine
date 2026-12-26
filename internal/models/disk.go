package models

import (
	"os"
	"path/filepath"
)

// ModelsDir is where Ollama keeps its models: $OLLAMA_MODELS if set, else
// .ollama/models in the home folder (%USERPROFILE% on Windows). Trace
// Engine's own copy of Ollama uses the same place.
func ModelsDir() string {
	if d := os.Getenv("OLLAMA_MODELS"); d != "" {
		return d
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".ollama", "models")
}

// FreeDiskGB is the free space, in GB, on the disk that holds path. A path
// that does not exist yet is measured at its nearest existing parent. 0 if
// it cannot be read.
func FreeDiskGB(path string) float64 {
	if path == "" {
		return 0
	}
	p := filepath.Clean(path)
	for {
		if _, err := os.Stat(p); err == nil {
			break
		}
		parent := filepath.Dir(p)
		if parent == p {
			return 0
		}
		p = parent
	}
	b, err := freeBytes(p)
	if err != nil {
		return 0
	}
	return float64(b) / 1e9
}
