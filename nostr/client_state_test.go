package nostr

import (
	"errors"
	"testing"
	"time"
)

func TestClientRelayStatusAndEvents(t *testing.T) {
	c := &Client{}
	c.SetRelayStatus("wss://relay.example", "connecting", "подключение")
	c.SetRelayStatus("wss://relay.example", "connected", "ok")
	c.NoteRelayEvent("wss://relay.example", 8698)
	c.SetRelayStatus("wss://relay.example", "reconnecting", "ошибка")
	c.SetRelayStatus("wss://other.example", "error", "dial")

	statuses := c.GetRelayStatuses()
	if len(statuses) != 2 {
		t.Fatalf("len(statuses) = %d, want 2", len(statuses))
	}

	byURL := map[string]RelayStatus{}
	for _, st := range statuses {
		byURL[st.URL] = st
	}

	s1, ok := byURL["wss://relay.example"]
	if !ok {
		t.Fatal("missing relay.example status")
	}
	if s1.Status != "reconnecting" {
		t.Fatalf("status = %q", s1.Status)
	}
	if s1.Connects != 1 {
		t.Fatalf("connects = %d, want 1", s1.Connects)
	}
	if s1.Reconnects != 1 {
		t.Fatalf("reconnects = %d, want 1", s1.Reconnects)
	}
	if s1.Errors != 1 {
		t.Fatalf("errors = %d, want 1", s1.Errors)
	}
	if s1.LastEventKind != 8698 || s1.LastEventAt == 0 {
		t.Fatalf("last event not recorded: %+v", s1)
	}
	if s1.UpdatedAt == 0 || s1.LastErrorAt == 0 {
		t.Fatalf("timestamps not set: %+v", s1)
	}

	s2 := byURL["wss://other.example"]
	if s2.Status != "error" || s2.Errors != 1 {
		t.Fatalf("unexpected status for other relay: %+v", s2)
	}

	// nil/empty guards must not panic
	var nilClient *Client
	nilClient.SetRelayStatus("wss://x", "connected", "")
	nilClient.NoteRelayEvent("wss://x", 1)
}

func TestClientCleanupMetrics(t *testing.T) {
	c := &Client{}
	if !c.GetLastCleanup().IsZero() {
		t.Fatal("expected zero last cleanup initially")
	}
	m := c.GetCleanupMetrics()
	if m.TotalRuns != 0 || m.LastError != "" {
		t.Fatalf("initial metrics = %+v", m)
	}

	t1 := time.Unix(1700000000, 0)
	c.SetCleanupResult(t1, 1, 2, 3, 4, 5, nil)
	m = c.GetCleanupMetrics()
	if m.TotalRuns != 1 || m.TotalErrors != 0 {
		t.Fatalf("metrics after success = %+v", m)
	}
	if m.LastDeletedIncoming != 1 || m.LastDeletedOldOwn != 2 || m.LastDeletedRequestBooks != 3 || m.LastDeletedResponseBooks != 4 || m.LastDeletedReceivedResp != 5 {
		t.Fatalf("deleted counters = %+v", m)
	}
	if c.GetLastCleanup().Unix() != t1.Unix() || m.LastSuccessAt != t1.Unix() {
		t.Fatalf("success time = %+v / %v", m, c.GetLastCleanup())
	}

	t2 := time.Unix(1700000100, 0)
	c.SetCleanupResult(t2, 0, 0, 0, 0, 0, errors.New("db error"))
	m = c.GetCleanupMetrics()
	if m.TotalRuns != 2 || m.TotalErrors != 1 {
		t.Fatalf("metrics after error = %+v", m)
	}
	if m.LastError == "" || m.LastErrorAt != t2.Unix() {
		t.Fatalf("error info = %+v", m)
	}
	if m.LastSuccessAt != t1.Unix() || c.GetLastCleanup().Unix() != t1.Unix() {
		t.Fatalf("last success changed unexpectedly: %+v / %v", m, c.GetLastCleanup())
	}

	c.SetLastCleanup(time.Unix(1700000200, 0))
	if c.GetLastCleanup().Unix() != 1700000200 {
		t.Fatalf("GetLastCleanup = %v", c.GetLastCleanup())
	}

	var nilClient *Client
	nilClient.SetLastCleanup(time.Now())
	nilClient.SetCleanupResult(time.Now(), 0, 0, 0, 0, 0, nil)
	if !nilClient.GetLastCleanup().IsZero() {
		t.Fatal("nil client last cleanup must be zero")
	}
}

func TestClientBasics(t *testing.T) {
	// zero-value client
	c0 := &Client{}
	if c0.GetPublicKey() != "" || c0.IsEnabled() || c0.GetBlacklist() != nil {
		t.Fatal("zero-value client must report empty/disabled state")
	}
	if c0.GetBlacklistFile() != "blacklist.txt" {
		t.Fatalf("default blacklist file = %q", c0.GetBlacklistFile())
	}

	bl := NewBlacklist()
	// IsEnabled requires private key, public key and enabled flag.
	c := &Client{enabled: true, publicKey: "abcd", privateKey: "priv", blacklist: bl}
	if !c.IsEnabled() || c.GetPublicKey() != "abcd" {
		t.Fatalf("client basics: enabled=%v key=%q", c.IsEnabled(), c.GetPublicKey())
	}
	if c.GetBlacklist() != bl {
		t.Fatal("GetBlacklist returned different instance")
	}
	if c.GetBlacklistFile() != "blacklist.txt" {
		t.Fatalf("blacklist file = %q", c.GetBlacklistFile())
	}
}
