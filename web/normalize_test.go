package web

import "testing"

func newNormalizationTestBook(t *testing.T, w *WebInterface) int {
	t.Helper()
	result, err := w.db.Exec("INSERT INTO books (title) VALUES ('Книга')")
	if err != nil {
		t.Fatal(err)
	}
	id, err := result.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	return int(id)
}

func TestUpdateBookAuthorsNormalizes(t *testing.T) {
	w, _ := newUploadTestInterface(t)
	bookID := newNormalizationTestBook(t, w)

	if err := w.updateBookAuthors(bookID, "  Иван   Петров , иван петров "); err != nil {
		t.Fatalf("updateBookAuthors: %v", err)
	}

	var authors, links int
	if err := w.db.QueryRow("SELECT COUNT(*) FROM authors").Scan(&authors); err != nil {
		t.Fatal(err)
	}
	if err := w.db.QueryRow("SELECT COUNT(*) FROM book_authors WHERE book_id = ?", bookID).Scan(&links); err != nil {
		t.Fatal(err)
	}
	if authors != 1 || links != 1 {
		t.Fatalf("authors=%d links=%d, want 1/1", authors, links)
	}

	var name string
	if err := w.db.QueryRow("SELECT full_name FROM authors").Scan(&name); err != nil {
		t.Fatal(err)
	}
	if name != "Иван Петров" {
		t.Fatalf("author name = %q, want %q", name, "Иван Петров")
	}
}

func TestUpdateBookFieldSeriesNormalizes(t *testing.T) {
	w, _ := newUploadTestInterface(t)
	bookID := newNormalizationTestBook(t, w)

	if err := w.updateBookField(bookID, "series", "  Тестовая   серия | 02 "); err != nil {
		t.Fatalf("updateBookField: %v", err)
	}

	var series, lower, number string
	if err := w.db.QueryRow("SELECT series, series_lower, series_number FROM books WHERE id = ?", bookID).
		Scan(&series, &lower, &number); err != nil {
		t.Fatal(err)
	}
	if series != "Тестовая серия" || lower != "тестовая серия" || number != "2" {
		t.Fatalf("series=%q lower=%q number=%q", series, lower, number)
	}
}
