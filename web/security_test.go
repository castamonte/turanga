package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"turanga/config"
	"turanga/nostr"
)

func newTestWebInterface() *WebInterface {
	return &WebInterface{
		config:       &config.Config{PasswordHash: "deadbeefdeadbeef"},
		sessions:     make(map[string]time.Time),
		authFailures: make(map[string]*authFailure),
	}
}

func TestSessionLifecycle(t *testing.T) {
	w := newTestWebInterface()

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	if w.isAuthenticated(req) {
		t.Fatal("request without a session must not be authenticated")
	}

	token, err := w.createSession()
	if err != nil {
		t.Fatalf("createSession: %v", err)
	}

	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
	if !w.isAuthenticated(req) {
		t.Fatal("request with a valid session must be authenticated")
	}

	w.destroySession(token)
	if w.isAuthenticated(req) {
		t.Fatal("request with a destroyed session must not be authenticated")
	}
}

func TestExpiredSessionIsRejected(t *testing.T) {
	w := newTestWebInterface()
	w.sessions["expired"] = time.Now().Add(-time.Second)

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "expired"})

	if w.isAuthenticated(req) {
		t.Fatal("expired session must not be authenticated")
	}
	if _, exists := w.sessions["expired"]; exists {
		t.Fatal("expired session must be removed from the store")
	}
}

func TestEmptyPasswordDisablesAdminAccess(t *testing.T) {
	w := newTestWebInterface()
	w.config.PasswordHash = ""

	token, err := w.createSession()
	if err != nil {
		t.Fatalf("createSession: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})

	if w.isAuthenticated(req) {
		t.Fatal("admin access must be disabled while no password is set")
	}
}

func TestSameOriginRequest(t *testing.T) {
	const host = "127.0.0.1:8698"

	tests := []struct {
		name    string
		origin  string
		referer string
		site    string
		want    bool
	}{
		{name: "non-browser client", want: true},
		{name: "same origin", origin: "http://" + host, want: true},
		{name: "foreign origin", origin: "http://evil.example", want: false},
		{name: "same referer", referer: "http://" + host + "/book/1", want: true},
		{name: "foreign referer", referer: "http://evil.example/page", want: false},
		{name: "same fetch site", site: "same-origin", want: true},
		{name: "cross fetch site", site: "cross-site", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "http://"+host+"/auth", nil)
			req.Host = host
			if tt.origin != "" {
				req.Header.Set("Origin", tt.origin)
			}
			if tt.referer != "" {
				req.Header.Set("Referer", tt.referer)
			}
			if tt.site != "" {
				req.Header.Set("Sec-Fetch-Site", tt.site)
			}
			if got := isSameOriginRequest(req); got != tt.want {
				t.Fatalf("isSameOriginRequest() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestMarkI2PRequest(t *testing.T) {
	var marked bool
	handler := MarkI2P(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		marked = isI2PRequest(r)
	}))

	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	if !marked {
		t.Fatal("request passed through MarkI2P must be marked as I2P")
	}

	if isI2PRequest(httptest.NewRequest(http.MethodGet, "/", nil)) {
		t.Fatal("plain request must not be marked as I2P")
	}
}

func TestAuthRateLimitBlacklist(t *testing.T) {
	dir := t.TempDir()
	cfg := config.DefaultConfig()
	cfg.BlacklistFile = filepath.Join(dir, "blacklist.txt")
	config.SetGlobalConfig(cfg)
	bl := nostr.NewBlacklist()
	if err := bl.SaveToFile(cfg.BlacklistFile); err != nil {
		t.Fatalf("SaveToFile: %v", err)
	}
	w := &WebInterface{
		config:       cfg,
		NostrClient:  &nostr.Client{},
		sessions:     make(map[string]time.Time),
		authFailures: make(map[string]*authFailure),
		rateBuckets:  make(map[string]*rateBucket),
	}
	// inject blacklist via exported setter? no. use NewClient is heavy; instead set through reflection-free way:
	// Nostr client exposes GetBlacklist() from its field; create minimal client via helper.
	w.NostrClient = nostr.NewTestClientWithBlacklist(bl, cfg)

	req := httptest.NewRequest(http.MethodPost, "/auth", nil)
	req.RemoteAddr = "203.0.113.5:1234"

	for i := 0; i < authMaxFailures-1; i++ {
		count, blacklisted, _, err := w.recordAuthFailure(req)
		if err != nil {
			t.Fatalf("recordAuthFailure: %v", err)
		}
		if blacklisted {
			t.Fatalf("must not be blacklisted at attempt %d", count)
		}
	}
	count, blacklisted, value, err := w.recordAuthFailure(req)
	if err != nil {
		t.Fatalf("recordAuthFailure: %v", err)
	}
	if !blacklisted || count != authMaxFailures || value != "203.0.113.5" {
		t.Fatalf("expected blacklist on %dth failure, got blacklisted=%v count=%d value=%q", authMaxFailures, blacklisted, count, value)
	}
	if !bl.IsAddressBlocked("203.0.113.5") {
		t.Fatal("IP must be in blacklist")
	}
	if blocked, _ := w.blockedClientAddress(req); blocked == "" {
		t.Fatal("blockedClientAddress must report blocked IP")
	}

	other := httptest.NewRequest(http.MethodPost, "/auth", nil)
	other.RemoteAddr = "203.0.113.6:1234"
	if blocked, _ := w.blockedClientAddress(other); blocked != "" {
		t.Fatal("another client must not be blocked")
	}
}

func TestPasswordHashFormat(t *testing.T) {
	hash := HashPassword("secret")
	if len(hash) != 16 {
		t.Fatalf("HashPassword() length = %d, want 16", len(hash))
	}
	if hash != HashPassword("secret") {
		t.Fatal("HashPassword() must be deterministic")
	}
}

func TestI2PBlacklistedDestinationForbidden(t *testing.T) {
	dir := t.TempDir()
	cfg := config.DefaultConfig()
	cfg.BlacklistFile = filepath.Join(dir, "blacklist.txt")
	config.SetGlobalConfig(cfg)
	bl := nostr.NewBlacklist()
	if err := bl.SaveToFile(cfg.BlacklistFile); err != nil {
		t.Fatalf("SaveToFile: %v", err)
	}
	w := &WebInterface{
		config:       cfg,
		NostrClient:  nostr.NewTestClientWithBlacklist(bl, cfg),
		sessions:     make(map[string]time.Time),
		authFailures: make(map[string]*authFailure),
		rateBuckets:  make(map[string]*rateBucket),
	}

	dest := strings.Repeat("a", 516)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = dest + ":12345"
	req = req.WithContext(context.WithValue(req.Context(), i2pRequestKey{}, true))

	rec := httptest.NewRecorder()
	reached := false
	w.SecurityMiddleware(http.HandlerFunc(func(wr http.ResponseWriter, r *http.Request) {
		reached = true
		wr.WriteHeader(http.StatusOK)
	})).ServeHTTP(rec, req) // not blocked yet
	if !reached || rec.Code != http.StatusOK {
		t.Fatalf("request should pass before blacklist: reached=%v code=%d", reached, rec.Code)
	}

	for i := 0; i < authMaxFailures-1; i++ {
		w.recordAuthFailure(req)
	}
	count, blacklisted, value, err := w.recordAuthFailure(req)
	if err != nil || !blacklisted || count != authMaxFailures || value != dest {
		t.Fatalf("recordAuthFailure = count=%d blacklisted=%v value=%q err=%v", count, blacklisted, value, err)
	}

	rec2 := httptest.NewRecorder()
	w.SecurityMiddleware(http.HandlerFunc(func(wr http.ResponseWriter, r *http.Request) {
		t.Fatal("blacklisted i2p destination must not reach handler")
	})).ServeHTTP(rec2, req)
	if rec2.Code != http.StatusForbidden {
		t.Fatalf("status=%d want 403", rec2.Code)
	}
}
