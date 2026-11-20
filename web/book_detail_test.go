package web

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"turanga/config"

	_ "github.com/mattn/go-sqlite3"
)

func newBookDetailTestWeb(t *testing.T) (*WebInterface, string) {
	t.Helper()
	root := t.TempDir()
	db, err := sql.Open("sqlite3", filepath.Join(root, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })

	_, err = db.Exec(`
		CREATE TABLE books (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			title TEXT,
			series TEXT,
			series_number TEXT,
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
			UNIQUE(book_id, author_id)
		);
		CREATE TABLE tags (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT UNIQUE);
		CREATE TABLE book_tags (book_id INTEGER, tag_id INTEGER, UNIQUE(book_id, tag_id));
	`)
	if err != nil {
		t.Fatal(err)
	}

	cfg := config.DefaultConfig()
	w := &WebInterface{
		db:           db,
		config:       cfg,
		rootPath:     "..",
		sessions:     make(map[string]time.Time),
		authFailures: make(map[string]*authFailure),
		rateBuckets:  make(map[string]*rateBucket),
	}
	return w, root
}

func TestShowBookDetailsByHash(t *testing.T) {
	w, _ := newBookDetailTestWeb(t)
	const hash = "0123456789abcdef"
	_, err := w.db.Exec(`INSERT INTO books (id,title,series,series_number,isbn,year,publisher,file_url,file_type,file_hash,file_size,over18)
		VALUES (1,'Тестовая книга','Серия','1','isbn','2020','Изд','/books/test.fb2','fb2',?,123,0)`, hash)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.db.Exec(`INSERT INTO authors (id,full_name,full_name_lower,last_name_lower) VALUES (1,'Иван Петров','иван петров','петров')`); err != nil {
		t.Fatal(err)
	}
	if _, err := w.db.Exec(`INSERT INTO book_authors (book_id,author_id) VALUES (1,1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := w.db.Exec(`INSERT INTO tags (id,name) VALUES (1,'fantasy')`); err != nil {
		t.Fatal(err)
	}
	if _, err := w.db.Exec(`INSERT INTO book_tags (book_id,tag_id) VALUES (1,1)`); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, "/book/"+hash, nil)
	rec := httptest.NewRecorder()
	w.ShowBookDetailsByHash(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{"Тестовая книга", "Иван Петров"} {
		if !strings.Contains(body, want) {
			t.Fatalf("response missing %q: %s", want, body)
		}
	}
	if strings.Contains(body, "/download/"+hash) {
		t.Fatal("direct download link must be hidden for unauthenticated users by default")
	}
}

func TestShowBookDetailsByHashValidation(t *testing.T) {
	w, _ := newBookDetailTestWeb(t)

	tests := []struct {
		name string
		path string
		code int
	}{
		{name: "missing", path: "/book/", code: http.StatusBadRequest},
		{name: "invalid format", path: "/book/not-a-hash", code: http.StatusBadRequest},
		{name: "not found", path: "/book/0123456789abcdef", code: http.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tt.path, nil)
			rec := httptest.NewRecorder()
			w.ShowBookDetailsByHash(rec, req)
			if rec.Code != tt.code {
				t.Fatalf("status = %d, want %d, body = %s", rec.Code, tt.code, rec.Body.String())
			}
		})
	}
}

func TestShowBookDetailsByHashOver18(t *testing.T) {
	w, _ := newBookDetailTestWeb(t)
	const hash = "fedcba9876543210"
	if _, err := w.db.Exec(`INSERT INTO books (id,title,file_type,file_hash,over18) VALUES (1,'Adult','fb2',?,1)`, hash); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, "/book/"+hash, nil)
	rec := httptest.NewRecorder()
	w.ShowBookDetailsByHash(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusForbidden)
	}
}
