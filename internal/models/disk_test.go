package models_test

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"aigate/internal/models"
)

func TestFreeDiskGBOnTempDir(t *testing.T) {
	dir := t.TempDir()
	if got := models.FreeDiskGB(dir); got <= 0 {
		t.Fatalf("free on %s: %v", dir, got)
	}
	// A folder that does not exist yet is measured where it would be made.
	if got := models.FreeDiskGB(filepath.Join(dir, "not", "yet")); got <= 0 {
		t.Fatalf("free beneath %s: %v", dir, got)
	}
}

func TestModelsDir(t *testing.T) {
	t.Setenv("OLLAMA_MODELS", filepath.Join(t.TempDir(), "elsewhere"))
	if got := models.ModelsDir(); got != os.Getenv("OLLAMA_MODELS") {
		t.Fatalf("with OLLAMA_MODELS: %q", got)
	}
	t.Setenv("OLLAMA_MODELS", "")
	home := t.TempDir()
	t.Setenv("HOME", home)
	if runtime.GOOS == "windows" {
		t.Setenv("USERPROFILE", home)
	}
	if got, want := models.ModelsDir(), filepath.Join(home, ".ollama", "models"); got != want {
		t.Fatalf("default: %q, want %q", got, want)
	}
}
