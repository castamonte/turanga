package scanner

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	_ "github.com/mattn/go-sqlite3"
)

func TestNormalizeHelpers(t *testing.T) {
	tests := []struct {
		name, in, want string
		fn             func(string) string
	}{
		{"name spaces", "  Иван   Петров \n", "Иван Петров", NormalizeName},
		{"author list", "Иван  Петров, иван петров, , Мария Иванова", "Иван Петров, Мария Иванова", NormalizeAuthorNames},
		{"series", "  Тестовая   серия ", "Тестовая серия", NormalizeSeriesName},
		{"number leading zero", "02", "2", NormalizeSeriesNumber},
		{"number fraction", "2 / 10", "2", NormalizeSeriesNumber},
		{"number word", "Том 3", "3", NormalizeSeriesNumber},
		{"number freeform", "2 тома", "2 тома", NormalizeSeriesNumber},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.fn(tt.in); got != tt.want {
				t.Fatalf("%q => %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestNormalizeAuthorsAndSeries(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test.db")
	database, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	SetDB(database)
	t.Cleanup(func() { SetDB(nil) })

	_, err = database.Exec(`
		CREATE TABLE books (id INTEGER PRIMARY KEY AUTOINCREMENT, series TEXT, series_lower TEXT, series_number TEXT);
		CREATE TABLE authors (id INTEGER PRIMARY KEY AUTOINCREMENT, full_name TEXT UNIQUE, full_name_lower TEXT, last_name_lower TEXT);
		CREATE TABLE book_authors (book_id INTEGER, author_id INTEGER, UNIQUE(book_id, author_id));
		INSERT INTO books (id, series, series_lower, series_number) VALUES (1, 'Серия  1', 'серия  1', '02'), (2, 'Другая', '', '1');
		INSERT INTO authors (id, full_name, full_name_lower, last_name_lower) VALUES
			(1, 'Иван  Петров', '', ''),
			(2, 'иван петров', 'иван петров', 'петров');
		INSERT INTO book_authors (book_id, author_id) VALUES (1, 1), (2, 1), (2, 2);
	`)
	if err != nil {
		t.Fatal(err)
	}

	if err := NormalizeAuthorsAndSeries(); err != nil {
		t.Fatalf("NormalizeAuthorsAndSeries: %v", err)
	}

	var series, seriesLower, number string
	if err := database.QueryRow("SELECT series, series_lower, series_number FROM books WHERE id = 1").Scan(&series, &seriesLower, &number); err != nil {
		t.Fatal(err)
	}
	if series != "Серия 1" || seriesLower != "серия 1" || number != "2" {
		t.Fatalf("book 1: series=%q lower=%q number=%q", series, seriesLower, number)
	}

	var count int
	if err := database.QueryRow("SELECT COUNT(*) FROM authors").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("authors count = %d, want 1", count)
	}
	var name, lower, last string
	if err := database.QueryRow("SELECT full_name, full_name_lower, last_name_lower FROM authors").Scan(&name, &lower, &last); err != nil {
		t.Fatal(err)
	}
	if name != "Иван Петров" || lower != "иван петров" || last != "петров" {
		t.Fatalf("author: %q / %q / %q", name, lower, last)
	}

	// Both books must stay linked to the surviving author exactly once.
	rows, err := database.Query("SELECT book_id, author_id FROM book_authors ORDER BY book_id")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	got := 0
	for rows.Next() {
		var bookID, authorID int
		if err := rows.Scan(&bookID, &authorID); err != nil {
			t.Fatal(err)
		}
		if authorID != 1 {
			t.Fatalf("book %d linked to author %d, want 1", bookID, authorID)
		}
		got++
	}
	if got != 2 {
		t.Fatalf("book_authors count = %d, want 2", got)
	}
}

func TestExtractMetadataWarnings(t *testing.T) {
	dir := t.TempDir()

	broken := filepath.Join(dir, "broken.fb2")
	if err := os.WriteFile(broken, []byte(`<FictionBook><description><title-info></title-info></description></FictionBook>`), 0644); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(broken)
	if err != nil {
		t.Fatal(err)
	}
	_, _, title, _, _, _, _, _, _, warnings, err := extractMetadata(broken, info)
	if err != nil {
		t.Fatalf("extractMetadata must not fail on broken metadata: %v", err)
	}
	if title != "" {
		t.Fatalf("partial title %q must be discarded", title)
	}
	if len(warnings) == 0 || warnings[0] == "" {
		t.Fatal("expected informative warning for broken FB2")
	}

	valid := filepath.Join(dir, "valid.fb2")
	if err := os.WriteFile(valid, []byte(`<?xml version="1.0" encoding="utf-8"?>
<FictionBook xmlns="http://www.gribuser.ru/xml/fictionbook/2.0">
  <description><title-info>
    <book-title>Тестовая книга</book-title>
    <author><first-name>Иван</first-name><last-name>Петров</last-name></author>
  </title-info></description>
  <body><section><p>Текст</p></section></body>
</FictionBook>`), 0644); err != nil {
		t.Fatal(err)
	}
	info, err = os.Stat(valid)
	if err != nil {
		t.Fatal(err)
	}
	_, _, title, _, _, _, _, _, _, warnings, err = extractMetadata(valid, info)
	if err != nil || title != "Тестовая книга" || len(warnings) != 0 {
		t.Fatalf("valid FB2: title=%q warnings=%v err=%v", title, warnings, err)
	}
}
