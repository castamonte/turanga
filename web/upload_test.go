package web

import (
	"bytes"
	"database/sql"
	"fmt"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"turanga/config"
	"turanga/scanner"

	_ "github.com/mattn/go-sqlite3"
)

const testFB2 = `<?xml version="1.0" encoding="utf-8"?>
<FictionBook xmlns="http://www.gribuser.ru/xml/fictionbook/2.0">
  <description>
    <title-info>
      <book-title>Тестовая книга</book-title>
      <author><first-name>Иван</first-name><last-name>Петров</last-name></author>
    </title-info>
  </description>
  <body><section><p>Текст</p></section></body>
</FictionBook>`

func newUploadTestInterface(t *testing.T) (*WebInterface, string) {
	t.Helper()

	root := t.TempDir()
	dbPath := filepath.Join(root, "turanga.db")
	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })

	_, err = db.Exec(`
		CREATE TABLE books (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			title TEXT,
			title_lower TEXT,
			series TEXT,
			series_lower TEXT,
			series_number TEXT,
			published_at TEXT,
			isbn TEXT,
			year TEXT,
			publisher TEXT,
			file_url TEXT,
			file_type TEXT,
			file_hash TEXT UNIQUE,
			file_size INTEGER,
			over18 INTEGER DEFAULT 0
		);
		CREATE TABLE authors (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			full_name TEXT UNIQUE,
			full_name_lower TEXT,
			last_name_lower TEXT
		);
		CREATE TABLE book_authors (
			book_id INTEGER,
			author_id INTEGER,
			FOREIGN KEY(book_id) REFERENCES books(id) ON DELETE CASCADE,
			FOREIGN KEY(author_id) REFERENCES authors(id) ON DELETE CASCADE,
			UNIQUE(book_id, author_id)
		);
	`)
	if err != nil {
		t.Fatal(err)
	}

	cfg := config.DefaultConfig()
	cfg.BooksDir = ""
	cfg.RenameBook = "no"
	config.SetGlobalConfig(cfg)
	scanner.SetDB(db)
	scanner.SetConfig(cfg)
	scanner.SetRootPath(root)

	return NewWebInterface(db, cfg, nil, nil, root, "test"), root
}

func writeTempBook(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestUploadRejectsUnsupportedFormat(t *testing.T) {
	w, root := newUploadTestInterface(t)
	path := writeTempBook(t, "note.txt", "plain text")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := w.processUploadedBook(path, info, "note.txt"); err == nil {
		t.Fatal("upload of .txt must fail")
	}

	if entries, err := os.ReadDir(filepath.Join(root, "books")); err == nil && len(entries) > 0 {
		t.Fatalf("unsupported file left in books/: %v", entries)
	}
}

func TestUploadSkipsDuplicateWithoutCopying(t *testing.T) {
	w, root := newUploadTestInterface(t)
	path := writeTempBook(t, "book.fb2", testFB2)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}

	hash, err := calculateFileHash(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.db.Exec(`
		INSERT INTO books (title, file_url, file_type, file_hash, file_size)
		VALUES ('Тестовая книга', ?, 'fb2', ?, ?)
	`, path, hash, info.Size()); err != nil {
		t.Fatal(err)
	}

	skipped, err := w.processUploadedBook(path, info, "book.fb2")
	if err != nil {
		t.Fatal(err)
	}
	if !skipped {
		t.Fatal("duplicate must be reported as skipped")
	}

	if entries, err := os.ReadDir(filepath.Join(root, "books")); err == nil && len(entries) > 0 {
		t.Fatalf("duplicate file was copied to books/: %v", entries)
	}
}

func TestUploadAndDownloadRussianFilename(t *testing.T) {
	w, root := newUploadTestInterface(t)
	const filename = "Русское имя.fb2"
	path := writeTempBook(t, filename, testFB2)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}

	skipped, err := w.processUploadedBook(path, info, filename)
	if err != nil {
		t.Fatal(err)
	}
	if skipped {
		t.Fatal("new book must not be skipped")
	}

	copiedPath := filepath.Join(root, "books", filename)
	if _, err := os.Stat(copiedPath); err != nil {
		t.Fatalf("book was not copied to books/: %v", err)
	}

	var hash string
	if err := w.db.QueryRow("SELECT file_hash FROM books").Scan(&hash); err != nil {
		t.Fatal(err)
	}

	// Direct downloads are closed to unauthenticated users by default.
	w.config.PasswordHash = HashPassword("secret")
	token, err := w.createSession()
	if err != nil {
		t.Fatalf("createSession: %v", err)
	}
	req := httptest.NewRequest("GET", "/download/"+hash, nil)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
	rec := httptest.NewRecorder()
	w.DownloadBookByHashHandler(rec, req)

	res := rec.Result()
	if res.StatusCode != 200 {
		t.Fatalf("download status = %d, body = %s", res.StatusCode, rec.Body.String())
	}
	mediaType, params, err := mime.ParseMediaType(res.Header.Get("Content-Disposition"))
	if err != nil {
		t.Fatal(err)
	}
	if mediaType != "attachment" {
		t.Fatalf("media type = %q", mediaType)
	}
	if params["filename"] != filename {
		t.Fatalf("filename = %q, want %q", params["filename"], filename)
	}

	// Повторная загрузка того же файла не должна создавать второй файл.
	skipped, err = w.processUploadedBook(path, info, filename)
	if err != nil {
		t.Fatal(err)
	}
	if !skipped {
		t.Fatal("second upload must be skipped")
	}
	if strings.Count(mustReadDir(t, filepath.Join(root, "books")), filename) != 1 {
		t.Fatal("duplicate upload created another file")
	}
}

func mustReadDir(t *testing.T, dir string) string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return strings.Join(names, "\n")
}

func TestUploadRejectsTooManyFiles(t *testing.T) {
	w, root := newUploadTestInterface(t)
	w.config.MaxUploadFiles = 2

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for i := 0; i < 3; i++ {
		part, err := writer.CreateFormFile("book_files", fmt.Sprintf("book%d.fb2", i))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write([]byte(testFB2)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodPost, "/upload", &body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	rec := httptest.NewRecorder()

	w.handleBookUpload(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "Too many files") {
		t.Fatalf("unexpected body: %s", rec.Body.String())
	}
	if entries, err := os.ReadDir(filepath.Join(root, "books")); err == nil && len(entries) > 0 {
		t.Fatalf("files were processed despite the limit: %v", entries)
	}
}
