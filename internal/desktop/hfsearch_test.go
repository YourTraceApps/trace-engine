package desktop_test

import (
	"testing"

	"aigate/internal/desktop"
)

func TestModelNameFromLink(t *testing.T) {
	for in, want := range map[string]string{
		"https://huggingface.co/unsloth/Qwen2.5-Coder-7B-Instruct-GGUF":           "hf.co/unsloth/Qwen2.5-Coder-7B-Instruct-GGUF",
		"https://huggingface.co/unsloth/Qwen2.5-Coder-7B-Instruct-GGUF/tree/main": "hf.co/unsloth/Qwen2.5-Coder-7B-Instruct-GGUF",
		"hf.co/bartowski/Llama-3.2-1B-Instruct-GGUF:Q4_K_M":                       "hf.co/bartowski/Llama-3.2-1B-Instruct-GGUF:Q4_K_M",
		"https://ollama.com/library/llama3.1:8b":                                  "llama3.1:8b",
		"ollama.com/someone/their-model":                                          "someone/their-model",
		"llama3.1:8b":                                                             "llama3.1:8b",
		"https://huggingface.co/unsloth":                                          "",
		"not a model; rm -rf":                                                     "",
		"":                                                                        "",
	} {
		if got := desktop.ModelNameFromLink(in); got != want {
			t.Errorf("%q: got %q want %q", in, got, want)
		}
	}
}

func TestNewFound(t *testing.T) {
	f := desktop.NewFound("unsloth/Qwen3-Coder-30B-A3B-Instruct-GGUF", 5, 30.5, 32)
	if f.Title != "Qwen3-Coder-30B-A3B-Instruct" || !f.Trusted || !f.Fits || f.PullName != "hf.co/unsloth/Qwen3-Coder-30B-A3B-Instruct-GGUF" {
		t.Fatalf("%+v", f)
	}
	if desktop.NewFound("x/y", 1, 30.5, 16).Fits {
		t.Fatal("30B should not fit 16 GB")
	}
}
