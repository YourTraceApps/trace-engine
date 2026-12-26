package apierr_test

import (
	"net/http/httptest"
	"strings"
	"testing"

	"aigate/internal/apierr"
)

func TestWriteShape(t *testing.T) {
	rec := httptest.NewRecorder()
	apierr.Write(rec, 401, "authentication_error", "not_connected", "This app is not connected.")
	if rec.Code != 401 {
		t.Fatal(rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatal(ct)
	}
	want := `{"error":{"message":"This app is not connected.","type":"authentication_error","code":"not_connected"}}`
	if strings.TrimSpace(rec.Body.String()) != want {
		t.Fatal(rec.Body.String())
	}
}
