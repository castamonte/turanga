package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestStatusReportsUnavailableI2P(t *testing.T) {
	w, _ := newUploadTestInterface(t)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/status", nil)

	w.StatusHandler(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusServiceUnavailable)
	}

	var resp statusResponse
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatal(err)
	}
	if resp.Status != "degraded" {
		t.Fatalf("overall status = %q, want degraded", resp.Status)
	}
	if resp.Database != "ok" {
		t.Fatalf("database status = %q, want ok", resp.Database)
	}
	if resp.I2P.Status != "unavailable" {
		t.Fatalf("i2p status = %q, want unavailable", resp.I2P.Status)
	}
	if resp.Nostr.Enabled {
		t.Fatalf("nostr enabled = true, want false")
	}
}
