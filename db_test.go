package main

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"turanga/config"

	_ "github.com/mattn/go-sqlite3"
)

func TestInitDBMigratesBookAuthorsCascade(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "turanga.db")

	raw, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = raw.Exec(`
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
			FOREIGN KEY(book_id) REFERENCES books(id),
			FOREIGN KEY(author_id) REFERENCES authors(id),
			UNIQUE(book_id, author_id)
		);
		INSERT INTO books (id, title) VALUES (1, 'Book 1'), (2, 'Book 2');
		INSERT INTO authors (id, full_name) VALUES (1, 'Author 1');
		INSERT INTO book_authors (book_id, author_id) VALUES (1, 1), (2, 1);
	`)
	if err != nil {
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}

	initDB(dir)
	defer db.Close()

	var schema string
	if err := db.QueryRow(`SELECT sql FROM sqlite_master WHERE type='table' AND name='book_authors'`).Scan(&schema); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.ToUpper(schema), "ON DELETE CASCADE") {
		t.Fatalf("book_authors has no ON DELETE CASCADE: %s", schema)
	}

	var foreignKeys int
	if err := db.QueryRow("PRAGMA foreign_keys").Scan(&foreignKeys); err != nil {
		t.Fatal(err)
	}
	if foreignKeys != 1 {
		t.Fatalf("foreign_keys = %d, want 1", foreignKeys)
	}

	var schemaVersion int
	if err := db.QueryRow("PRAGMA user_version").Scan(&schemaVersion); err != nil {
		t.Fatal(err)
	}
	if schemaVersion != currentSchemaVersion {
		t.Fatalf("schema version = %d, want %d", schemaVersion, currentSchemaVersion)
	}

	var links int
	if err := db.QueryRow("SELECT count(*) FROM book_authors").Scan(&links); err != nil {
		t.Fatal(err)
	}
	if links != 2 {
		t.Fatalf("book_authors rows = %d, want 2", links)
	}

	if _, err := db.Exec("DELETE FROM books WHERE id = 1"); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT count(*) FROM book_authors WHERE book_id = 1").Scan(&links); err != nil {
		t.Fatal(err)
	}
	if links != 0 {
		t.Fatalf("book_authors rows remain after deleting book: %d", links)
	}
}

func TestRelocateBookFilesChecksHash(t *testing.T) {
	dir := t.TempDir()
	initDB(dir)
	defer db.Close()

	booksDir := filepath.Join(dir, "books")
	if err := os.MkdirAll(booksDir, 0755); err != nil {
		t.Fatal(err)
	}

	bookPath := filepath.Join(booksDir, "book.fb2")
	if err := os.WriteFile(bookPath, []byte("current content"), 0644); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(bookPath)
	if err != nil {
		t.Fatal(err)
	}

	oldPath := filepath.Join(dir, "old", "book.fb2")
	wrongHash := strings.Repeat("0", 16)
	if _, err := db.Exec(`
		INSERT INTO books (title, file_url, file_type, file_hash, file_size)
		VALUES ('Book', ?, 'fb2', ?, ?)
	`, oldPath, wrongHash, info.Size()); err != nil {
		t.Fatal(err)
	}

	cfg := config.DefaultConfig()
	cfg.BooksDir = "books"

	if err := relocateBookFiles(dir, cfg); err != nil {
		t.Fatal(err)
	}

	var fileURL string
	if err := db.QueryRow("SELECT file_url FROM books").Scan(&fileURL); err != nil {
		t.Fatal(err)
	}
	if fileURL != oldPath {
		t.Fatalf("path changed for file with a different hash: %q", fileURL)
	}

	correctHash, err := hashFile(bookPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE books SET file_hash = ?", correctHash); err != nil {
		t.Fatal(err)
	}
	if err := relocateBookFiles(dir, cfg); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT file_url FROM books").Scan(&fileURL); err != nil {
		t.Fatal(err)
	}
	if fileURL != bookPath {
		t.Fatalf("path = %q, want %q", fileURL, bookPath)
	}
}
