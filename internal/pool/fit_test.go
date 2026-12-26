package pool

import (
	"encoding/json"
	"testing"

	"aigate/internal/models"
)

const gb = int64(1e9)

func TestFits(t *testing.T) {
	sixteenAt75 := AllowedGB(models.System{MemoryGB: 16}, 75)
	if sixteenAt75 != 12 {
		t.Fatalf("16 GB at 75%% = %v, want 12", sixteenAt75)
	}
	if !Fits(8*gb, sixteenAt75) {
		t.Fatal("8 GB should fit 12 GB allowed")
	}
	if Fits(8*gb, 9.6) {
		t.Fatal("8 GB should not fit 9.6 GB allowed")
	}
	if !Fits(int64(17.7*1e9), 24) {
		t.Fatal("17.7 GB should fit 24 GB allowed")
	}
}

func TestAllowedUsesSystemMemory(t *testing.T) {
	if got := AllowedGB(models.System{MemoryGB: 64, GPUMemoryGB: 6}, 75); got != 48 {
		t.Fatalf("64 GB with a 6 GB card: got %v, want 48", got)
	}
	if got := AllowedGB(models.System{MemoryGB: 32}, 50); got != 16 {
		t.Fatalf("no graphics memory: got %v, want 16", got)
	}
	if got := AllowedGB(models.System{GPUMemoryGB: 12}, 75); got != 0 {
		t.Fatalf("unknown system memory: got %v, want 0", got)
	}
}

// A memory size given in GB (gatewayd --memory-gb) may have a fraction.
func TestAllowedOfGB(t *testing.T) {
	if got := AllowedOfGB(1.2, 90); got < 1.0799 || got > 1.0801 {
		t.Fatalf("1.2 GB at 90%%: got %v, want 1.08", got)
	}
	if got := AllowedOfGB(0, 90); got != 0 {
		t.Fatalf("no memory: got %v, want 0", got)
	}
}

// A status from a member on the build before rules has no why and no
// allowed_gb: it is sharing, with 75% of its memory assumed.
func TestOldMemberStatusAssumesDefaultCap(t *testing.T) {
	var s Status
	old := `{"id":"x","name":"Old PC","port":47632,"sharing":true,"busy":0,"loaded":[],"models":[{"name":"m:8b","size_bytes":8000000000}],"memory_gb":16,"gpu":false,"at":"2026-12-01T00:00:00Z"}`
	require(t, json.Unmarshal([]byte(old), &s) == nil, "decode")
	if !s.Sharing || s.Why != "" || s.AllowedGB != 0 {
		t.Fatalf("decoded %+v", s)
	}
	if got := EffectiveAllowedGB(s); got != 12 {
		t.Fatalf("effective cap %v, want 12", got)
	}
	if !Fits(s.Models[0].SizeBytes, EffectiveAllowedGB(s)) {
		t.Fatal("8 GB model should fit an old 16 GB member")
	}
}

// A status with the new fields left empty keeps the older shape on the
// wire, so an old member reads it as before.
func TestNewStatusOmitsEmptyFields(t *testing.T) {
	b, _ := json.Marshal(Status{Sharing: true})
	var m map[string]any
	require(t, json.Unmarshal(b, &m) == nil, "decode")
	for _, k := range []string{"why", "allowed_gb", "free_disk_gb", "fetching"} {
		if _, ok := m[k]; ok {
			t.Errorf("%s sent while empty", k)
		}
	}
}
