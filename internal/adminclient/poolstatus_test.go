package adminclient

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPoolStatusMarshalsNoModelsAsEmptyList(t *testing.T) {
	b, err := json.Marshal(PoolStatus{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"models":[]`) {
		t.Fatalf("got %s", b)
	}
}
