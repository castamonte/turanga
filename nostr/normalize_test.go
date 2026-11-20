package nostr

import (
	"strings"
	"testing"
)

func TestNormalizeNostrResponseFileType(t *testing.T) {
	tests := []struct {
		in   string
		want string
		ok   bool
	}{
		{"epub", "epub", true},
		{" FB2 ", "fb2", true},
		{"pdf", "pdf", true},
		{"fb2.zip", "fb2.zip", true},
		{"FB2ZIP", "fb2.zip", true},
		{"application/epub+zip", "epub", true},
		{"djvu", "djvu", true},
		{"mobi", "mobi", true},
		{"", "", false},
		{"exe", "", false},
	}
	for _, tt := range tests {
		got, ok := normalizeNostrResponseFileType(tt.in)
		if got != tt.want || ok != tt.ok {
			t.Fatalf("normalizeNostrResponseFileType(%q) = (%q,%v), want (%q,%v)", tt.in, got, ok, tt.want, tt.ok)
		}
	}
}

func TestNormalizeNostrResponseI2PAddress(t *testing.T) {
	valid := "http://abcdefghijklmnopqrstuvwxyz234567abcdefghijklmnopqrst.b32.i2p/book.epub"
	got, ok := normalizeNostrResponseI2PAddress(valid)
	if !ok || got != valid {
		t.Fatalf("expected valid address, got (%q,%v)", got, ok)
	}
	for _, bad := range []string{
		"",
		"https://abcdefghijklmnopqrstuvwxyz234567abcdefghijklmnopqrst.b32.i2p/book.epub",
		"http://example.com/book.epub",
		"http://user@abcdefghijklmnopqrstuvwxyz234567abcdefghijklmnopqrst.b32.i2p/book.epub",
		"http://notb32.i2p/book.epub",
		"not-a-url",
	} {
		if _, ok := normalizeNostrResponseI2PAddress(bad); ok {
			t.Fatalf("expected invalid: %q", bad)
		}
	}
}

func TestNormalizeNostrResponseBook(t *testing.T) {
	validHash := "0123456789abcdef"
	validAddr := "http://abcdefghijklmnopqrstuvwxyz234567abcdefghijklmnopqrst.b32.i2p/file.fb2"

	book, ok := normalizeNostrResponseBook(BookResponseData{
		ID:           123,
		Title:        "  Заголовок  ",
		Authors:      []string{" Автор ", "", "Другой"},
		Series:       " Серия ",
		SeriesNumber: " 1 ",
		FileType:     "FB2",
		FileHash:     "0123456789ABCDEF",
		FileSize:     42,
		I2PAddress:   validAddr,
	})
	if !ok {
		t.Fatal("expected valid book")
	}
	if book.FileHash != validHash {
		t.Fatalf("file_hash = %q", book.FileHash)
	}
	if book.FileType != "fb2" {
		t.Fatalf("file_type = %q", book.FileType)
	}
	if book.ID != 0 {
		t.Fatalf("ID must be reset, got %d", book.ID)
	}
	if book.Title != "Заголовок" || len(book.Authors) != 2 {
		t.Fatalf("normalized book = %+v", book)
	}

	// missing/invalid required fields
	cases := []BookResponseData{
		{Title: "t", FileType: "fb2", FileHash: "bad", FileSize: 1, I2PAddress: validAddr},
		{Title: "t", FileType: "exe", FileHash: validHash, FileSize: 1, I2PAddress: validAddr},
		{Title: "t", FileType: "fb2", FileHash: validHash, FileSize: 1, I2PAddress: "http://example.com/x"},
		{Title: "t", FileType: "fb2", FileHash: validHash, FileSize: -1, I2PAddress: validAddr},
		{Title: "t", FileType: "fb2", FileHash: validHash, FileSize: maxNostrResponseBookFileSize + 1, I2PAddress: validAddr},
	}
	for i, c := range cases {
		if _, ok := normalizeNostrResponseBook(c); ok {
			t.Fatalf("case %d: expected invalid", i)
		}
	}

	// empty title becomes fallback
	book, ok = normalizeNostrResponseBook(BookResponseData{
		FileType: "epub", FileHash: validHash, FileSize: 0, I2PAddress: validAddr,
	})
	if !ok || book.Title != "Без названия" {
		t.Fatalf("expected fallback title, got (%+v,%v)", book, ok)
	}
}

func TestTruncateNostrString(t *testing.T) {
	if got := truncateNostrString("  abc  ", 10); got != "abc" {
		t.Fatalf("got %q", got)
	}
	long := strings.Repeat("ж", 10)
	if got := truncateNostrString(long, 5); got != strings.Repeat("ж", 5) {
		t.Fatalf("got %q", got)
	}
}
