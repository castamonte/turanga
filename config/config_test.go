package config

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestDefaultConfigHidesDirectDownloadForUnauth(t *testing.T) {
	if DefaultConfig().ShowDirectDownloadToUnauth {
		t.Fatal("show_direct_download_to_unauth must default to false")
	}
}

func TestGetNostrRelaysUsesOnlyConfig(t *testing.T) {
	cfg := &Config{NostrRelays: " wss://relay.test/one , , wss://relay.test/two "}
	if got := strings.Join(cfg.GetNostrRelays(), ","); got != "wss://relay.test/one,wss://relay.test/two" {
		t.Fatalf("GetNostrRelays = %q", got)
	}
	if got := (&Config{}).GetNostrRelays(); len(got) != 0 {
		t.Fatalf("empty config relays = %v, want none", got)
	}
	if got := (*Config)(nil).GetNostrRelays(); len(got) != 0 {
		t.Fatalf("nil config relays = %v, want none", got)
	}
}

func TestSaveConfigWritesMaxUploadFilesAndPreservesUnknownKeys(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "turanga.conf")

	if err := os.WriteFile(path, []byte("custom_key = keep\ndebug = true\n"), 0600); err != nil {
		t.Fatal(err)
	}

	cfg := DefaultConfig()
	cfg.MaxUploadFiles = 7
	cfg.PasswordHash = "password-hash"
	cfg.NostrPrivateKey = "nsec-test"
	cfg.I2PKeys = "i2p-keys"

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
	if loaded.NostrPrivateKey != cfg.NostrPrivateKey {
		t.Fatalf("nostr_private_key = %q, want %q", loaded.NostrPrivateKey, cfg.NostrPrivateKey)
	}
	if loaded.I2PKeys != cfg.I2PKeys {
		t.Fatalf("i2p_keys = %q, want %q", loaded.I2PKeys, cfg.I2PKeys)
	}
	if loaded.ShowDirectDownloadToUnauth {
		t.Fatal("show_direct_download_to_unauth must be saved as false by default")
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

func TestSaveConfigWritesAllKnownKeys(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "turanga.conf")

	cfg := DefaultConfig()
	if err := cfg.SaveConfig(path); err != nil {
		t.Fatal(err)
	}

	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(content)

	for _, key := range []string{
		"debug",
		"port",
		"bind_addr",
		"books_dir",
		"rename_book",
		"password_hash",
		"catalog_title",
		"pagination_threshold",
		"nostr_private_key",
		"nostr_relays",
		"blacklist_file",
		"max_requests_per_day",
		"max_upload_files",
		"local_sam_api",
		"i2p_keys",
		"i2p_socks_proxy",
		"verify_hash_on_download",
		"verify_hash_before_nostr_response",
		"show_direct_download_to_unauth",
	} {
		if !strings.Contains(text, key) {
			t.Errorf("config file does not contain key %q", key)
		}
	}
}

func TestLoadConfigCreatesFileWithAllKnownKeys(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "turanga.conf")

	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg == nil {
		t.Fatal("nil config")
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(content)
	for _, key := range []string{
		"debug", "port", "bind_addr", "books_dir", "rename_book", "password_hash",
		"catalog_title", "pagination_threshold", "nostr_private_key", "nostr_relays",
		"blacklist_file", "max_requests_per_day", "max_upload_files", "local_sam_api",
		"i2p_keys", "i2p_socks_proxy", "verify_hash_on_download", "verify_hash_before_nostr_response",
		"show_direct_download_to_unauth",
	} {
		if !strings.Contains(text, key) {
			t.Errorf("initial config file does not contain key %q", key)
		}
	}
}
