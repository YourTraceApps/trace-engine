package pool

import (
	"encoding/json"
	"strings"
	"testing"
)

// A status keeps the members it has no field for, in place, so a build
// with an extension and one without read each other's statuses.
func TestStatusKeepsUnknownMembers(t *testing.T) {
	in := `{"id":"a","name":"A","port":1,"sharing":true,"busy":0,"loaded":null,"models":null,` +
		`"memory_gb":8,"gpu":false,"can_combine":false,"at":"2026-01-02T03:04:05Z",` +
		`"business":{"id":"b1","epoch":2},"Name2":7,"gone":null}`
	var s Status
	if err := json.Unmarshal([]byte(in), &s); err != nil {
		t.Fatal(err)
	}
	if s.ID != "a" || s.MemoryGB != 8 || len(s.Extra) != 2 || string(s.Extra["business"]) != `{"id":"b1","epoch":2}` {
		t.Fatalf("decoded %+v", s)
	}
	out, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(string(out), `,"Name2":7,"business":{"id":"b1","epoch":2}}`) {
		t.Fatalf("encoded %s", out)
	}
	// Inside a heartbeat too.
	body, err := json.Marshal(StatusBody{Status: s})
	if err != nil || !strings.Contains(string(body), `"business":{"id":"b1","epoch":2}`) {
		t.Fatalf("body %s %v", body, err)
	}
	// No extras: exactly the status's own JSON.
	s.Extra = nil
	plain, _ := json.Marshal(s)
	if strings.Contains(string(plain), "business") || !json.Valid(plain) {
		t.Fatalf("plain %s", plain)
	}
}

// An extra member can never replace one of the message's own.
func TestExtraCannotReplaceAField(t *testing.T) {
	s := Status{ID: "real", Extra: Extra{"ID": json.RawMessage(`"forged"`), "id": json.RawMessage(`"forged"`), "x": json.RawMessage(`1`)}}
	out, _ := json.Marshal(s)
	var back Status
	if err := json.Unmarshal(out, &back); err != nil || back.ID != "real" || len(back.Extra) != 1 {
		t.Fatalf("%s %+v %v", out, back, err)
	}
	if strings.Count(string(out), `"id"`) != 1 || strings.Contains(string(out), "forged") {
		t.Fatalf("encoded %s", out)
	}
}
