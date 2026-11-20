package web

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"turanga/config"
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

func TestIsLocalRequest(t *testing.T) {
	local := httptest.NewRequest(http.MethodGet, "/", nil)
	local.RemoteAddr = "127.0.0.1:1234"
	if !isLocalRequest(local) {
		t.Fatal("loopback request must be treated as local")
	}

	ipv6 := httptest.NewRequest(http.MethodGet, "/", nil)
	ipv6.RemoteAddr = "[::1]:1234"
	if !isLocalRequest(ipv6) {
		t.Fatal("IPv6 loopback request must be treated as local")
	}

	remote := httptest.NewRequest(http.MethodGet, "/", nil)
	remote.RemoteAddr = "203.0.113.5:1234"
	if isLocalRequest(remote) {
		t.Fatal("external request must not be treated as local")
	}
}

func TestAuthRateLimit(t *testing.T) {
	w := newTestWebInterface()
	req := httptest.NewRequest(http.MethodPost, "/auth", nil)
	req.RemoteAddr = "203.0.113.5:1234"

	for i := 0; i < authMaxFailures; i++ {
		w.recordAuthFailure(req)
	}
	if _, blocked := w.authBlocked(req); !blocked {
		t.Fatal("client must be blocked after too many failed attempts")
	}

	other := httptest.NewRequest(http.MethodPost, "/auth", nil)
	other.RemoteAddr = "203.0.113.6:1234"
	if _, blocked := w.authBlocked(other); blocked {
		t.Fatal("another client must not be blocked")
	}

	w.clearAuthFailures(req)
	if _, blocked := w.authBlocked(req); blocked {
		t.Fatal("client must be unblocked after clearing failures")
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
