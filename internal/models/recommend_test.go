package models_test

import (
	"testing"

	"aigate/internal/models"
)

func TestRecommend(t *testing.T) {
	for mem, want := range map[int]string{64: "qwen3.8:27b", 32: "qwen3.8:27b", 24: "gpt-oss:20b", 16: "gemma4:12b", 8: "qwen3.5:4b", 4: ""} {
		c, ok := models.Recommend(mem)
		if (want == "") == ok || c.Name != want {
			t.Errorf("%d GB: got %q %v", mem, c.Name, ok)
		}
	}
}

func TestThisMac(t *testing.T) {
	s := models.ThisMac()
	if s.MemoryGB < 4 || s.MemoryGB > 4096 {
		t.Fatalf("memory %d GB looks wrong", s.MemoryGB)
	}
	t.Logf("%+v", s)
}
