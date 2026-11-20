package config

import (
	"path/filepath"
	"testing"
)

func TestGetAbsolutePath(t *testing.T) {
	cfg := DefaultConfig()
	root := t.TempDir()

	if got, want := cfg.GetAbsolutePath(root, "books"), filepath.Join(root, "books"); got != want {
		t.Fatalf("GetAbsolutePath(relative) = %q, want %q", got, want)
	}

	absolute := filepath.Join(root, "elsewhere", "books")
	if got := cfg.GetAbsolutePath(root, absolute); got != absolute {
		t.Fatalf("GetAbsolutePath(absolute) = %q, want %q", got, absolute)
	}
}

func TestGetBooksDirAbs(t *testing.T) {
	root := t.TempDir()

	cfg := DefaultConfig()
	cfg.BooksDir = "library"
	if got, want := cfg.GetBooksDirAbs(root), filepath.Join(root, "library"); got != want {
		t.Fatalf("GetBooksDirAbs(relative) = %q, want %q", got, want)
	}

	absolute := filepath.Join(root, "absolute-books")
	cfg.BooksDir = absolute
	if got := cfg.GetBooksDirAbs(root); got != absolute {
		t.Fatalf("GetBooksDirAbs(absolute) = %q, want %q", got, absolute)
	}
}

func TestGetBindAddr(t *testing.T) {
	tests := []struct {
		name string
		addr string
		want string
	}{
		{name: "default", addr: "", want: "127.0.0.1"},
		{name: "trimmed", addr: "  0.0.0.0  ", want: "0.0.0.0"},
		{name: "custom", addr: "::1", want: "::1"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.BindAddr = tt.addr
			if got := cfg.GetBindAddr(); got != tt.want {
				t.Fatalf("GetBindAddr() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestGetRenameBook(t *testing.T) {
	tests := []struct {
		value string
		want  string
	}{
		{value: "", want: "no"},
		{value: "no", want: "no"},
		{value: "autit", want: "autit"},
		{value: "hash", want: "hash"},
		{value: "bogus", want: "no"},
	}

	for _, tt := range tests {
		cfg := DefaultConfig()
		cfg.RenameBook = tt.value
		if got := cfg.GetRenameBook(); got != tt.want {
			t.Fatalf("GetRenameBook(%q) = %q, want %q", tt.value, got, tt.want)
		}
	}
}

func TestGetCatalogTitle(t *testing.T) {
	cfg := DefaultConfig()
	if got := cfg.GetCatalogTitle(); got != "Turanga - Каталог книг" {
		t.Fatalf("default catalog title = %q", got)
	}

	cfg.CatalogTitle = "Моя библиотека"
	if got := cfg.GetCatalogTitle(); got != "Моя библиотека" {
		t.Fatalf("custom catalog title = %q", got)
	}
}

func TestGetMaxUploadFiles(t *testing.T) {
	tests := []struct {
		name  string
		value int
		want  int
	}{
		{name: "default", value: DefaultMaxUploadFiles, want: DefaultMaxUploadFiles},
		{name: "custom", value: 3, want: 3},
		{name: "zero", value: 0, want: DefaultMaxUploadFiles},
		{name: "negative", value: -5, want: DefaultMaxUploadFiles},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.MaxUploadFiles = tt.value
			if got := cfg.GetMaxUploadFiles(); got != tt.want {
				t.Fatalf("GetMaxUploadFiles() = %d, want %d", got, tt.want)
			}
		})
	}
}
