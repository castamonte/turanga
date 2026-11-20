package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"turanga/config"
)

func newAuthTestWeb(t *testing.T) (*WebInterface, *config.Config) {
	t.Helper()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "turanga.conf")
	cfg, err := config.LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	cfg.PasswordHash = ""
	if err := cfg.SaveConfig(cfgPath); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	w := &WebInterface{
		config:       cfg,
		rootPath:     "..",
		sessions:     make(map[string]time.Time),
		authFailures: make(map[string]*authFailure),
		rateBuckets:  make(map[string]*rateBucket),
	}
	config.SetGlobalConfig(cfg)
	return w, cfg
}

func TestAuthSetupAndLoginFlow(t *testing.T) {
	w, cfg := newAuthTestWeb(t)

	// GET /auth in setup mode renders setup form.
	req := httptest.NewRequest(http.MethodGet, "/auth", nil)
	rec := httptest.NewRecorder()
	w.AuthHandler(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /auth status = %d, body = %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "Сохранить пароль") || !strings.Contains(body, `name="password"`) || !strings.Contains(body, "Задайте пароль администратора") {
		t.Fatalf("setup form not rendered: %s", body)
	}

	// Too short password is rejected and password not saved.
	form := url.Values{"password": {"123"}}
	req = httptest.NewRequest(http.MethodPost, "/auth", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	w.checkPassword(rec, req)
	if cfg.PasswordHash != "" {
		t.Fatal("password hash must not be set for too short password")
	}
	if !strings.Contains(rec.Body.String(), "не менее") {
		t.Fatalf("expected short-password error, got: %s", rec.Body.String())
	}

	// Valid setup sets password and creates session.
	form = url.Values{"password": {"secret"}}
	req = httptest.NewRequest(http.MethodPost, "/auth", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Host = "127.0.0.1:8698"
	rec = httptest.NewRecorder()
	w.checkPassword(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("setup POST status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if cfg.PasswordHash == "" {
		t.Fatal("password hash was not saved")
	}
	if cfg.PasswordHash != HashPassword("secret") {
		t.Fatal("unexpected password hash value")
	}
	var sessionCookie *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == sessionCookieName {
			sessionCookie = c
			break
		}
	}
	if sessionCookie == nil || sessionCookie.Value == "" {
		t.Fatal("session cookie not set after setup")
	}

	// Wrong password keeps auth and records failure.
	bad := url.Values{"password": {"wrong"}}
	req = httptest.NewRequest(http.MethodPost, "/auth", strings.NewReader(bad.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.RemoteAddr = "203.0.113.10:1234"
	rec = httptest.NewRecorder()
	w.checkPassword(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("wrong password status = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "Неверный пароль") {
		t.Fatalf("expected wrong-password message, got: %s", rec.Body.String())
	}

	// Correct password logs in.
	okForm := url.Values{"password": {"secret"}}
	req = httptest.NewRequest(http.MethodPost, "/auth", strings.NewReader(okForm.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Host = "127.0.0.1:8698"
	req.RemoteAddr = "203.0.113.10:1234"
	rec = httptest.NewRecorder()
	w.checkPassword(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("login status = %d, body = %s", rec.Code, rec.Body.String())
	}
}

func TestLogoutHandlerClearsSession(t *testing.T) {
	w := &WebInterface{
		config:       &config.Config{PasswordHash: HashPassword("secret")},
		rootPath:     "..",
		sessions:     make(map[string]time.Time),
		authFailures: make(map[string]*authFailure),
		rateBuckets:  make(map[string]*rateBucket),
	}
	token, err := w.createSession()
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/logout", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
	rec := httptest.NewRecorder()
	w.LogoutHandler(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("logout status = %d", rec.Code)
	}
	if _, ok := w.sessions[token]; ok {
		t.Fatal("session must be removed on logout")
	}
}
