package opds

import (
	"database/sql"
	"io"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"turanga/config"
	"turanga/models"

	_ "github.com/mattn/go-sqlite3"
)

func setupOPDSTest(t *testing.T) *sql.DB {
	t.Helper()

	config.SetGlobalConfig(config.DefaultConfig())
	SetRootPath(t.TempDir())

	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "opds.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })

	_, err = db.Exec(`
		CREATE TABLE books (
			id INTEGER PRIMARY KEY,
			title TEXT,
			title_lower TEXT,
			series TEXT,
			series_number TEXT,
			published_at TEXT,
			isbn TEXT,
			year TEXT,
			publisher TEXT,
			file_url TEXT,
			file_type TEXT,
			file_hash TEXT,
			over18 INTEGER
		);
		CREATE TABLE authors (
			id INTEGER PRIMARY KEY,
			full_name TEXT,
			full_name_lower TEXT
		);
		CREATE TABLE book_authors (
			book_id INTEGER,
			author_id INTEGER
		);
	`)
	if err != nil {
		t.Fatal(err)
	}

	_, err = db.Exec(`
		INSERT INTO books VALUES
			(1, 'Бета', 'бета', 'Серия', '1', '', '', '', '', '/books/beta.epub', 'epub', 'hash1', 0),
			(2, 'Альфа', 'альфа', '', '', '', '', '', '', '/books/alpha.epub', 'epub', 'hash2', NULL),
			(3, 'Секретная', 'секретная', '', '', '', '', '', '', '/books/secret.epub', 'epub', 'hash3', 1),
			(4, 'Документ', 'документ', '', '', '', '', '', '', '/books/doc.pdf', 'pdf', 'hash4', 0);
		INSERT INTO authors VALUES (1, 'Петров Иван', 'петров иван');
		INSERT INTO book_authors VALUES (1, 1);
	`)
	if err != nil {
		t.Fatal(err)
	}

	return db
}

func TestGetMimeType(t *testing.T) {
	tests := map[string]string{
		"fb2":     "application/fb2+xml",
		"FB2":     "application/fb2+xml",
		"fb2.zip": "application/fb2+zip",
		"epub":    "application/epub+zip",
		"pdf":     "application/pdf",
		"djvu":    "image/vnd.djvu",
		"djv":     "image/vnd.djvu",
		"txt":     "text/plain",
		"unknown": "application/octet-stream",
	}

	for fileType, want := range tests {
		if got := GetMimeType(fileType); got != want {
			t.Fatalf("GetMimeType(%q) = %q, want %q", fileType, got, want)
		}
	}
}

func TestGetFileExtension(t *testing.T) {
	tests := map[string]string{
		"fb2":     "fb2",
		"FB2.ZIP": "fb2.zip",
		"epub":    "epub",
		"djvu":    "djvu",
		"djv":     "djv",
		"custom":  "custom",
		"":        "file",
	}

	for fileType, want := range tests {
		if got := GetFileExtension(fileType); got != want {
			t.Fatalf("GetFileExtension(%q) = %q, want %q", fileType, got, want)
		}
	}
}

func TestDownloadURL(t *testing.T) {
	if got := DownloadURL("00d70768b65be7d8"); got != "/download/00d70768b65be7d8" {
		t.Fatalf("DownloadURL() = %q", got)
	}
	if got := DownloadURL(""); got != "" {
		t.Fatalf("DownloadURL(empty) = %q", got)
	}
}

func TestGetMimeTypeFromPath(t *testing.T) {
	tests := map[string]string{
		"cover.png":  "image/png",
		"cover.JPG":  "image/jpeg",
		"cover.jpeg": "image/jpeg",
		"cover.gif":  "image/gif",
		"cover.webp": "image/webp",
		"cover.bmp":  "image/png",
	}

	for path, want := range tests {
		if got := GetMimeTypeFromPath(path); got != want {
			t.Fatalf("GetMimeTypeFromPath(%q) = %q, want %q", path, got, want)
		}
	}
}

func TestFormatBookContentForOPDS(t *testing.T) {
	if got := FormatBookContentForOPDS(&models.Book{}); got != "Информация отсутствует" {
		t.Fatalf("empty book content = %q", got)
	}

	book := &models.Book{
		Series:       "Серия",
		SeriesNumber: "2",
		Annotation:   "Аннотация",
	}
	got := FormatBookContentForOPDS(book)
	if !strings.Contains(got, "Серия: Серия #2") {
		t.Fatalf("series is missing from content: %q", got)
	}
	if !strings.Contains(got, "Аннотация") {
		t.Fatalf("annotation is missing from content: %q", got)
	}

	longBook := &models.Book{Annotation: strings.Repeat("а", 3000)}
	longContent := FormatBookContentForOPDS(longBook)
	if !strings.HasSuffix(longContent, "...") {
		t.Fatalf("long annotation was not truncated: %q", longContent[len(longContent)-10:])
	}
	if strings.Contains(longContent, strings.Repeat("а", 2100)) {
		t.Fatal("long annotation was not truncated")
	}
}

func TestCreatePlaceholdersAndConvertToInterfaceSlice(t *testing.T) {
	if got := CreatePlaceholders(0); got != "" {
		t.Fatalf("CreatePlaceholders(0) = %q", got)
	}
	if got := CreatePlaceholders(-1); got != "" {
		t.Fatalf("CreatePlaceholders(-1) = %q", got)
	}
	if got := CreatePlaceholders(3); got != "?,?,?" {
		t.Fatalf("CreatePlaceholders(3) = %q", got)
	}

	converted := ConvertToInterfaceSlice([]int{1, 2, 3})
	if len(converted) != 3 || converted[0] != 1 || converted[2] != 3 {
		t.Fatalf("ConvertToInterfaceSlice() = %#v", converted)
	}
	if len(ConvertToInterfaceSlice(nil)) != 0 {
		t.Fatal("ConvertToInterfaceSlice(nil) must be empty")
	}
}

func TestSortBooks(t *testing.T) {
	books := map[int]*models.Book{
		1: {ID: 1, Title: "бета"},
		2: {ID: 2, Title: "Альфа"},
		3: {ID: 3, Title: "гамма"},
	}

	byTitle := SortBooksByTitle(books)
	if len(byTitle) != 3 || byTitle[0].Title != "Альфа" || byTitle[2].Title != "гамма" {
		t.Fatalf("SortBooksByTitle() order: %v", bookTitles(byTitle))
	}

	byID := SortBooksByID(books)
	if len(byID) != 3 || byID[0].ID != 3 || byID[2].ID != 1 {
		t.Fatalf("SortBooksByID() order: %v", bookIDs(byID))
	}
}

func bookTitles(books []*models.Book) []string {
	titles := make([]string, len(books))
	for i, book := range books {
		titles[i] = book.Title
	}
	return titles
}

func bookIDs(books []*models.Book) []int {
	ids := make([]int, len(books))
	for i, book := range books {
		ids[i] = book.ID
	}
	return ids
}

func TestCreateNavigationEntry(t *testing.T) {
	entry := CreateNavigationEntry(
		"Авторы",
		"turanga:authors",
		"Все авторы",
		"/opds/authors",
		"subsection",
		"/covers/example.png",
	)

	if entry.Title != "Авторы" || entry.ID != "urn:turanga:authors" {
		t.Fatalf("unexpected entry: %#v", entry)
	}
	if entry.Content.Text != "Все авторы" || entry.Content.Type != "text" {
		t.Fatalf("unexpected content: %#v", entry.Content)
	}
	if len(entry.Links) != 2 {
		t.Fatalf("links = %d, want 2", len(entry.Links))
	}
	if entry.Links[0].Href != "/opds/authors" || entry.Links[0].Rel != "subsection" {
		t.Fatalf("unexpected navigation link: %#v", entry.Links[0])
	}
	if entry.Links[1].Type != "image/png" || entry.Links[1].Rel != "http://opds-spec.org/thumbnail" {
		t.Fatalf("unexpected thumbnail link: %#v", entry.Links[1])
	}

	withoutThumbnail := CreateNavigationEntry("Авторы", "id", "text", "/href", "subsection", "")
	if len(withoutThumbnail.Links) != 1 {
		t.Fatalf("links without thumbnail = %d, want 1", len(withoutThumbnail.Links))
	}
}

func TestCreateAcquisitionEntry(t *testing.T) {
	if entry := CreateAcquisitionEntry(&models.Book{ID: 1, Title: "Без файлов"}); entry.Title != "" {
		t.Fatalf("book without files must produce an empty entry: %#v", entry)
	}

	book := &models.Book{
		ID:           7,
		Title:        "Книга",
		Series:       "Серия",
		SeriesNumber: "2",
		Annotation:   "Аннотация",
		Authors:      []models.Author{{FullName: "Иван Петров"}},
		Files: []models.BookFile{{
			Type:     "epub",
			FileHash: "abc123",
		}},
	}

	entry := CreateAcquisitionEntry(book)
	if entry.Title != "Книга" || entry.ID != "urn:turanga:book:7" {
		t.Fatalf("unexpected entry: %#v", entry)
	}
	if len(entry.Authors) != 1 || entry.Authors[0].Name != "Иван Петров" {
		t.Fatalf("unexpected authors: %#v", entry.Authors)
	}
	if !strings.Contains(entry.Content.Text, "Аннотация") {
		t.Fatalf("annotation is missing: %q", entry.Content.Text)
	}

	var cover, thumbnail, acquisition *models.Link
	for i := range entry.Links {
		switch entry.Links[i].Rel {
		case "http://opds-spec.org/image":
			cover = &entry.Links[i]
		case "http://opds-spec.org/image/thumbnail":
			thumbnail = &entry.Links[i]
		case "http://opds-spec.org/acquisition":
			acquisition = &entry.Links[i]
		}
	}
	if cover == nil || cover.Href != "/covers/abc123.jpg" {
		t.Fatalf("unexpected cover link: %#v", cover)
	}
	if thumbnail == nil || thumbnail.Href != "/covers/abc123.jpg" {
		t.Fatalf("unexpected thumbnail link: %#v", thumbnail)
	}
	if acquisition == nil {
		t.Fatal("acquisition link is missing")
	}
	if acquisition.Href != "/download/abc123" {
		t.Fatalf("unexpected acquisition href: %q", acquisition.Href)
	}
	if acquisition.Type != "application/epub+zip" {
		t.Fatalf("unexpected acquisition type: %q", acquisition.Type)
	}
}

func TestRenderOPDSFeed(t *testing.T) {
	tests := []struct {
		name          string
		isAcquisition bool
		wantKind      string
	}{
		{name: "navigation", isAcquisition: false, wantKind: "kind=navigation"},
		{name: "acquisition", isAcquisition: true, wantKind: "kind=acquisition"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			req := httptest.NewRequest("GET", "http://example.com/feed", nil)
			entry := CreateNavigationEntry("Запись", "id", "text", "/href", "subsection", "")
			RenderOPDSFeed(recorder, req, "Каталог <script>", "", []models.Entry{entry}, tt.isAcquisition)

			result := recorder.Result()
			defer result.Body.Close()

			contentType := result.Header.Get("Content-Type")
			if !strings.Contains(contentType, "application/atom+xml") ||
				!strings.Contains(contentType, "profile=opds-catalog") {
				t.Fatalf("unexpected content type: %q", contentType)
			}
			if !strings.Contains(contentType, tt.wantKind) {
				t.Fatalf("content type %q does not contain %q", contentType, tt.wantKind)
			}

			body, err := io.ReadAll(result.Body)
			if err != nil {
				t.Fatal(err)
			}
			xmlBody := string(body)
			if !strings.Contains(xmlBody, "<feed") {
				t.Fatalf("response is not an Atom feed: %q", xmlBody)
			}
			if strings.Contains(xmlBody, "<script>") {
				t.Fatal("feed title was not XML-escaped")
			}
			if !strings.Contains(xmlBody, "&lt;script&gt;") {
				t.Fatalf("escaped title is missing: %q", xmlBody)
			}
			if !strings.Contains(xmlBody, `rel="self"`) || !strings.Contains(xmlBody, "http://example.com/feed") {
				t.Fatalf("self link is missing: %q", xmlBody)
			}
		})
	}
}

func TestGetBooksByIDs(t *testing.T) {
	db := setupOPDSTest(t)

	books, err := GetBooksByIDs(db, []int{1, 2, 3, 4})
	if err != nil {
		t.Fatal(err)
	}

	if len(books) != 2 {
		t.Fatalf("books = %d, want 2 (over18 and unsupported types excluded)", len(books))
	}
	if books[1] == nil || books[1].Title != "Бета" {
		t.Fatalf("book 1 = %#v", books[1])
	}
	if len(books[1].Authors) != 1 || books[1].Authors[0].FullName != "Петров Иван" {
		t.Fatalf("book 1 authors = %#v", books[1].Authors)
	}
	if len(books[1].Files) != 1 || books[1].Files[0].URL != "/download/hash1" {
		t.Fatalf("book 1 files = %#v", books[1].Files)
	}
	if books[2] == nil || books[2].Title != "Альфа" || len(books[2].Authors) != 0 {
		t.Fatalf("book 2 = %#v", books[2])
	}

	empty, err := GetBooksByIDs(db, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(empty) != 0 {
		t.Fatalf("empty request returned %d books", len(empty))
	}
}

func TestGetBooksByLetter(t *testing.T) {
	db := setupOPDSTest(t)

	books, err := GetBooksByLetter(db, "б", "title")
	if err != nil {
		t.Fatal(err)
	}
	if len(books) != 1 {
		t.Fatalf("books on 'б' = %d, want 1", len(books))
	}
	if books[1] == nil || books[1].Title != "Бета" {
		t.Fatalf("unexpected book: %#v", books[1])
	}

	books, err = GetBooksByLetter(db, "А", "title")
	if err != nil {
		t.Fatal(err)
	}
	if len(books) != 1 {
		t.Fatalf("books on 'А' = %d, want 1", len(books))
	}
	if books[2] == nil || books[2].Title != "Альфа" {
		t.Fatalf("unexpected book: %#v", books[2])
	}
}
