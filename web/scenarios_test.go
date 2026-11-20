package web

import (
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"turanga/config"
	"turanga/i2p"
)

// newScenarioWeb creates a web interface with an authenticated session and
// the small Nostr table needed by the request page.
func newScenarioWeb(t *testing.T) (*WebInterface, string, string) {
	t.Helper()
	w, root := newUploadTestInterface(t)
	// Handlers load templates relative to rootPath; keep them pointing at the
	// repository's web/templates while using the temp dir for data files.
	w.rootPath = ".."
	cfg := config.GetConfig()
	cfg.PasswordHash = HashPassword("secret")

	token, err := w.createSession()
	if err != nil {
		t.Fatalf("createSession: %v", err)
	}
	if _, err := w.db.Exec(`
		CREATE TABLE IF NOT EXISTS tags (id INTEGER PRIMARY KEY, name TEXT);
		CREATE TABLE IF NOT EXISTS book_tags (book_id INTEGER, tag_id INTEGER);
		CREATE TABLE IF NOT EXISTS nostr_book_requests (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			event_id TEXT UNIQUE NOT NULL, pubkey TEXT NOT NULL,
			author TEXT, series TEXT, title TEXT, file_hash TEXT, isbn TEXT,
			created_at INTEGER NOT NULL,
			processed BOOLEAN NOT NULL DEFAULT FALSE,
			sent BOOLEAN NOT NULL DEFAULT FALSE
		)
	`); err != nil {
		t.Fatalf("create nostr_book_requests: %v", err)
	}
	return w, token, root
}

func addScenarioBook(t *testing.T, w *WebInterface, root, hash, title string, over18 bool) string {
	t.Helper()
	booksDir := filepath.Join(root, "books")
	if err := os.MkdirAll(booksDir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(booksDir, hash+".fb2")
	content := "<?xml version=\"1.0\"?><FictionBook></FictionBook>"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := w.db.Exec(`
		INSERT INTO books (title, title_lower, file_url, file_type, file_hash, file_size, over18)
		VALUES (?, ?, ?, 'fb2', ?, ?, ?)
	`, title, strings.ToLower(title), path, hash, len(content), over18); err != nil {
		t.Fatal(err)
	}
	return path
}

func authenticatedRequest(method, target, token string) *http.Request {
	req := httptest.NewRequest(method, target, nil)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
	return req
}

func TestBookPageByHashScenario(t *testing.T) {
	w, token, root := newScenarioWeb(t)
	// This scenario checks the page with the public download link enabled.
	config.GetConfig().ShowDirectDownloadToUnauth = true
	const hash = "0123456789abcdef"
	addScenarioBook(t, w, root, hash, "Тестовая книга", false)

	rec := httptest.NewRecorder()
	w.ShowBookDetailsByHash(rec, httptest.NewRequest(http.MethodGet, "/book/"+hash, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("book page status = %d, body = %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{
		"Тестовая книга",
		"/download/" + hash,
		"/identicon/" + hash + ".png",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("book page missing %q", want)
		}
	}

	rec = httptest.NewRecorder()
	w.ShowBookDetailsByHash(rec, httptest.NewRequest(http.MethodGet, "/book/not-a-hash", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid hash status = %d, want 400", rec.Code)
	}

	rec = httptest.NewRecorder()
	w.ShowBookDetailsByHash(rec, httptest.NewRequest(http.MethodGet, "/book/fedcba9876543210", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown hash status = %d, want 404", rec.Code)
	}

	// 18+ books require authentication.
	const adultHash = "1111111111111111"
	addScenarioBook(t, w, root, adultHash, "Взрослая книга", true)
	rec = httptest.NewRecorder()
	w.ShowBookDetailsByHash(rec, httptest.NewRequest(http.MethodGet, "/book/"+adultHash, nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("unauthenticated adult book status = %d, want 403", rec.Code)
	}

	// Через I2P книги 18+ доступны без авторизации.
	markedRec := httptest.NewRecorder()
	markedHandler := MarkI2P(http.HandlerFunc(w.ShowBookDetailsByHash))
	markedHandler.ServeHTTP(markedRec, httptest.NewRequest(http.MethodGet, "/book/"+adultHash, nil))
	if markedRec.Code != http.StatusOK {
		t.Fatalf("I2P adult book status = %d", markedRec.Code)
	}

	rec = httptest.NewRecorder()
	w.ShowBookDetailsByHash(rec, authenticatedRequest(http.MethodGet, "/book/"+adultHash, token))
	if rec.Code != http.StatusOK {
		t.Fatalf("authenticated adult book status = %d", rec.Code)
	}
}

func TestDirectDownloadVisibilityScenario(t *testing.T) {
	w, token, root := newScenarioWeb(t)
	const hash = "2222222222222222"
	path := addScenarioBook(t, w, root, hash, "Скачиваемая книга", false)
	cfg := config.GetConfig()
	cfg.ShowDirectDownloadToUnauth = false

	download := func(req *http.Request) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		w.DownloadBookByHashHandler(rec, req)
		return rec
	}

	rec := download(httptest.NewRequest(http.MethodGet, "/download/"+hash, nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("unauthenticated direct download status = %d, want 403", rec.Code)
	}

	// I2P requests keep direct downloads available even with the flag off.
	markedReq := httptest.NewRequest(http.MethodGet, "/download/"+hash, nil)
	markedHandler := MarkI2P(http.HandlerFunc(w.DownloadBookByHashHandler))
	markedRec := httptest.NewRecorder()
	markedHandler.ServeHTTP(markedRec, markedReq)
	if markedRec.Code != http.StatusOK {
		t.Fatalf("I2P direct download status = %d, body = %s", markedRec.Code, markedRec.Body.String())
	}
	if !strings.Contains(markedRec.Body.String(), "FictionBook") {
		t.Fatalf("I2P download did not serve the file: %q", markedRec.Body.String())
	}

	rec = download(authenticatedRequest(http.MethodGet, "/download/"+hash, token))
	if rec.Code != http.StatusOK {
		t.Fatalf("authenticated direct download status = %d", rec.Code)
	}

	// With the flag enabled the link is public again.
	cfg.ShowDirectDownloadToUnauth = true
	rec = download(httptest.NewRequest(http.MethodGet, "/download/"+hash, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("public direct download status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if mediaType, _, err := mime.ParseMediaType(rec.Header().Get("Content-Disposition")); err != nil || mediaType != "attachment" {
		t.Fatalf("Content-Disposition = %q, err = %v", rec.Header().Get("Content-Disposition"), err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("downloaded book disappeared: %v", err)
	}
}

func TestRequestPageAndSubmissionScenario(t *testing.T) {
	w, token, _ := newScenarioWeb(t)

	rec := httptest.NewRecorder()
	w.ShowRequestFormHandler(rec, httptest.NewRequest(http.MethodGet, "/request?new=1", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated request page status = %d", rec.Code)
	}

	// The diagnostics page is available even when I2P and Nostr are not ready.
	rec = httptest.NewRecorder()
	w.ShowRequestFormHandler(rec, authenticatedRequest(http.MethodGet, "/request?new=1", token))
	if rec.Code != http.StatusOK {
		t.Fatalf("request page status = %d, body = %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "Состояние I2P и Nostr") || !strings.Contains(body, "I2P") {
		t.Fatalf("request diagnostics not rendered: %s", body)
	}
	if strings.Contains(body, `id="nostr-request-form"`) {
		t.Fatal("request form must not be rendered when I2P/Nostr are not ready")
	}

	form := url.Values{"author": {"Лев Толстой"}}
	req := httptest.NewRequest(http.MethodPost, "/request", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
	rec = httptest.NewRecorder()
	w.HandleRequestFormHandler(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("request submission status = %d, want 503", rec.Code)
	}
}

func TestInitialPasswordSetupBlockedViaI2P(t *testing.T) {
	w, cfg := newAuthTestWeb(t)
	handler := MarkI2P(http.HandlerFunc(w.checkPassword))

	form := url.Values{"password": {"secret"}}
	req := httptest.NewRequest(http.MethodPost, "/auth", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("I2P setup status = %d, want 403; body = %s", rec.Code, rec.Body.String())
	}
	if cfg.PasswordHash != "" {
		t.Fatal("password must not be configured from an I2P request")
	}
}

func TestStatusWithFailingI2PClient(t *testing.T) {
	w, _, _ := newScenarioWeb(t)
	client := i2p.NewClient("127.0.0.1:7656", "Turanga", 8698, config.GetConfig())
	client.SetError(errors.New("SAM bridge down"))
	w.i2pClient = client

	rec := httptest.NewRecorder()
	w.StatusHandler(rec, httptest.NewRequest(http.MethodGet, "/status", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
	var resp statusResponse
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatal(err)
	}
	if resp.Status != "degraded" || resp.Database != "ok" {
		t.Fatalf("status response = %+v", resp)
	}
	if resp.I2P.Status != "error" || !strings.Contains(resp.I2P.Message, "SAM bridge down") {
		t.Fatalf("i2p status = %+v", resp.I2P)
	}
}
