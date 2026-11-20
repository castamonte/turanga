package scanner

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"turanga/config"
)

const testFB2Full = `<?xml version="1.0" encoding="utf-8"?>
<FictionBook xmlns="http://www.gribuser.ru/xml/fictionbook/2.0">
  <description>
    <title-info>
      <book-title>Тестовая книга</book-title>
      <annotation>Краткое описание книги</annotation>
      <author>
        <first-name>Иван</first-name>
        <middle-name>Сергеевич</middle-name>
        <last-name>Петров</last-name>
      </author>
      <sequence name="Тестовая серия" number="3"/>
    </title-info>
    <publish-info>
      <publisher>Тестовое издательство</publisher>
      <year>2021</year>
      <isbn>978-5-00000-000-0</isbn>
    </publish-info>
  </description>
  <body><section><p>Текст</p></section></body>
</FictionBook>`

const testEPUBContainer = `<?xml version="1.0" encoding="utf-8"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
  <rootfiles>
    <rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/>
  </rootfiles>
</container>`

const testEPUBOPF = `<?xml version="1.0" encoding="utf-8"?>
<package xmlns="http://www.idpf.org/2007/opf" version="2.0" unique-identifier="book-id">
  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
    <dc:title>EPUB книга</dc:title>
    <dc:creator>Мария Иванова</dc:creator>
    <dc:description>Описание EPUB книги</dc:description>
    <dc:identifier id="book-id" scheme="ISBN">9780306406157</dc:identifier>
    <dc:date>2020-05-01</dc:date>
    <dc:publisher>EPUB издательство</dc:publisher>
    <meta name="calibre:series" content="EPUB серия"/>
    <meta name="calibre:series_index" content="2"/>
  </metadata>
</package>`

func useTestConfig(t *testing.T) {
	t.Helper()
	config.SetGlobalConfig(config.DefaultConfig())
}

func writeZip(t *testing.T, path string, entries map[string]string) {
	t.Helper()

	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()

	writer := zip.NewWriter(file)
	for name, content := range entries {
		entry, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestSanitizeFilename(t *testing.T) {
	longName := strings.Repeat("a", 300) + ".fb2"

	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "empty", in: "", want: "unnamed"},
		{name: "invalid characters", in: "book:name?.fb2", want: "book_name_.fb2"},
		{name: "control characters", in: "bad\x01name.fb2", want: "bad_name.fb2"},
		{name: "trailing dots and spaces", in: "book.fb2. ", want: "book.fb2"},
		{name: "dots only", in: "..", want: "unnamed"},
		{name: "keeps directory", in: filepath.Join("sub", "book.fb2"), want: filepath.Join("sub", "book.fb2")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := sanitizeFilename(tt.in); got != tt.want {
				t.Fatalf("sanitizeFilename(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}

	got := sanitizeFilename(longName)
	if base := filepath.Base(got); len(base) > 200 {
		t.Fatalf("sanitized filename is too long: %d bytes", len(base))
	}
	if filepath.Ext(got) != ".fb2" {
		t.Fatalf("sanitized filename lost its extension: %q", got)
	}
}

func TestIsSupportedBookFile(t *testing.T) {
	tests := []struct {
		filename string
		want     bool
	}{
		{filename: "book.fb2", want: true},
		{filename: "BOOK.EPUB", want: true},
		{filename: "book.pdf", want: true},
		{filename: "book.djvu", want: true},
		{filename: "book.fb2.zip", want: true},
		{filename: "BOOK.FB2.ZIP", want: true},
		{filename: "book.zip", want: false},
		{filename: "book.txt", want: false},
		{filename: "book.fb2.gz", want: false},
		{filename: "book", want: false},
	}

	for _, tt := range tests {
		if got := IsSupportedBookFile(tt.filename); got != tt.want {
			t.Fatalf("IsSupportedBookFile(%q) = %v, want %v", tt.filename, got, tt.want)
		}
	}
}

func TestIsValidISBN(t *testing.T) {
	valid := []string{
		"0306406152",
		"0-306-40615-2",
		"9780306406157",
		"978-0-306-40615-7",
		"080442957X",
	}
	for _, isbn := range valid {
		if !IsValidISBN(isbn) {
			t.Fatalf("IsValidISBN(%q) = false, want true", isbn)
		}
	}

	invalid := []string{
		"",
		"123",
		"0306406153",
		"9780306406158",
		"abcdefghij",
		"978030640615X",
	}
	for _, isbn := range invalid {
		if IsValidISBN(isbn) {
			t.Fatalf("IsValidISBN(%q) = true, want false", isbn)
		}
	}
}

func TestExtractFB2Metadata(t *testing.T) {
	useTestConfig(t)

	path := filepath.Join(t.TempDir(), "book.fb2")
	if err := os.WriteFile(path, []byte(testFB2Full), 0644); err != nil {
		t.Fatal(err)
	}

	author, title, annotation, isbn, year, publisher, series, seriesNumber, err := ExtractFB2Metadata(path)
	if err != nil {
		t.Fatal(err)
	}

	if author != "Иван Петров" {
		t.Fatalf("author = %q, want %q", author, "Иван Петров")
	}
	if title != "Тестовая книга" {
		t.Fatalf("title = %q", title)
	}
	if annotation != "Краткое описание книги" {
		t.Fatalf("annotation = %q", annotation)
	}
	if isbn != "978-5-00000-000-0" {
		t.Fatalf("isbn = %q", isbn)
	}
	if year != "2021" {
		t.Fatalf("year = %q", year)
	}
	if publisher != "Тестовое издательство" {
		t.Fatalf("publisher = %q", publisher)
	}
	if series != "Тестовая серия" || seriesNumber != "3" {
		t.Fatalf("series = %q #%q", series, seriesNumber)
	}
}

func TestExtractFB2MetadataRequiresTitle(t *testing.T) {
	useTestConfig(t)

	path := filepath.Join(t.TempDir(), "book.fb2")
	content := `<?xml version="1.0" encoding="utf-8"?>
<FictionBook xmlns="http://www.gribuser.ru/xml/fictionbook/2.0">
  <description><title-info><author><first-name>Иван</first-name></author></title-info></description>
</FictionBook>`
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	if _, _, _, _, _, _, _, _, err := ExtractFB2Metadata(path); err == nil {
		t.Fatal("FB2 without a title must be rejected")
	}
}

func TestExtractFB2ZipMetadata(t *testing.T) {
	useTestConfig(t)

	path := filepath.Join(t.TempDir(), "book.fb2.zip")
	writeZip(t, path, map[string]string{
		"book.fb2": testFB2Full,
	})

	_, title, _, _, _, _, series, seriesNumber, err := ExtractFB2ZipMetadata(path)
	if err != nil {
		t.Fatal(err)
	}
	if title != "Тестовая книга" {
		t.Fatalf("title = %q", title)
	}
	if series != "Тестовая серия" || seriesNumber != "3" {
		t.Fatalf("series = %q #%q", series, seriesNumber)
	}
}

func TestExtractFB2ZipMetadataWithoutFB2(t *testing.T) {
	useTestConfig(t)

	path := filepath.Join(t.TempDir(), "book.fb2.zip")
	writeZip(t, path, map[string]string{
		"readme.txt": "no book here",
	})

	if _, _, _, _, _, _, _, _, err := ExtractFB2ZipMetadata(path); err == nil {
		t.Fatal("archive without an FB2 file must be rejected")
	}
}

func TestExtractEPUBMetadata(t *testing.T) {
	path := filepath.Join(t.TempDir(), "book.epub")
	writeZip(t, path, map[string]string{
		"mimetype":               "application/epub+zip",
		"META-INF/container.xml": testEPUBContainer,
		"OEBPS/content.opf":      testEPUBOPF,
	})

	author, title, annotation, isbn, year, publisher, series, seriesNumber, err := ExtractEPUBMetadata(path)
	if err != nil {
		t.Fatal(err)
	}

	if author != "Мария Иванова" {
		t.Fatalf("author = %q", author)
	}
	if title != "EPUB книга" {
		t.Fatalf("title = %q", title)
	}
	if annotation != "Описание EPUB книги" {
		t.Fatalf("annotation = %q", annotation)
	}
	if isbn != "9780306406157" {
		t.Fatalf("isbn = %q", isbn)
	}
	if year != "2020" {
		t.Fatalf("year = %q", year)
	}
	if publisher != "EPUB издательство" {
		t.Fatalf("publisher = %q", publisher)
	}
	if series != "EPUB серия" || seriesNumber != "2" {
		t.Fatalf("series = %q #%q", series, seriesNumber)
	}
}

func TestExtractEPUBMetadataRequiresTitle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "book.epub")
	writeZip(t, path, map[string]string{
		"META-INF/container.xml": testEPUBContainer,
		"OEBPS/content.opf": `<?xml version="1.0" encoding="utf-8"?>
<package xmlns="http://www.idpf.org/2007/opf" version="2.0">
  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
    <dc:creator>Мария Иванова</dc:creator>
  </metadata>
</package>`,
	})

	if _, _, _, _, _, _, _, _, err := ExtractEPUBMetadata(path); err == nil {
		t.Fatal("EPUB without a title must be rejected")
	}
}

func TestExtractEPUBMetadataWithoutContainer(t *testing.T) {
	path := filepath.Join(t.TempDir(), "book.epub")
	writeZip(t, path, map[string]string{
		"OEBPS/content.opf": testEPUBOPF,
	})

	if _, _, _, _, _, _, _, _, err := ExtractEPUBMetadata(path); err == nil {
		t.Fatal("EPUB without container.xml must be rejected")
	}
}
