package config

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestSaveConfigWritesMaxUploadFilesAndPreservesUnknownKeys(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "turanga.conf")

	if err := os.WriteFile(path, []byte("custom_key = keep\ndebug = true\n"), 0600); err != nil {
		t.Fatal(err)
	}

	cfg := DefaultConfig()
	cfg.MaxUploadFiles = 7
	cfg.PasswordHash = "password-hash"

	if err := cfg.SaveConfig(path); err != nil {
		t.Fatal(err)
	}

	loaded, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.MaxUploadFiles != 7 {
		t.Fatalf("max_upload_files = %d, want 7", loaded.MaxUploadFiles)
	}
	if loaded.PasswordHash != cfg.PasswordHash {
		t.Fatalf("password_hash = %q, want %q", loaded.PasswordHash, cfg.PasswordHash)
	}

	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(content), "custom_key") {
		t.Fatal("unknown key was lost while saving config")
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("config mode = %o, want 600", info.Mode().Perm())
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("temporary config files left behind: %v", entries)
	}
}

func TestSaveConfigConcurrent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "turanga.conf")
	cfg := DefaultConfig()
	cfg.MaxUploadFiles = 9

	const workers = 16
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- cfg.SaveConfig(path)
		}()
	}
	wg.Wait()
	close(errs)

	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent SaveConfig failed: %v", err)
		}
	}

	loaded, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("config is corrupted after concurrent saves: %v", err)
	}
	if loaded.MaxUploadFiles != 9 {
		t.Fatalf("max_upload_files = %d, want 9", loaded.MaxUploadFiles)
	}
}
