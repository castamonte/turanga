package nostr

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"turanga/config"

	"github.com/nbd-wtf/go-nostr/nip19"
)

func setupBlacklistTest(t *testing.T) {
	t.Helper()
	config.SetGlobalConfig(config.DefaultConfig())
}

func TestBlacklistLoadFromFile(t *testing.T) {
	setupBlacklistTest(t)

	fileHash := "0123456789abcdef"
	hexPubkey := strings.Repeat("a", 64)
	prefixedPubkey := "0x" + strings.Repeat("b", 64)
	npubKey, err := nip19.EncodePublicKey(hexPubkey)
	if err != nil {
		t.Fatal(err)
	}
	invalid := strings.Repeat("z", 63)

	path := filepath.Join(t.TempDir(), "blacklist.txt")
	content := strings.Join([]string{
		"# комментарий",
		"",
		fileHash,
		hexPubkey,
		prefixedPubkey,
		npubKey,
		invalid,
	}, "\n")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	blacklist := NewBlacklist()
	if err := blacklist.LoadFromFile(path); err != nil {
		t.Fatal(err)
	}

	if !blacklist.IsFileHashBlocked(fileHash) {
		t.Fatal("file hash was not loaded")
	}
	if !blacklist.IsPubkeyBlocked(hexPubkey) {
		t.Fatal("hex pubkey was not loaded")
	}
	if !blacklist.IsPubkeyBlocked(prefixedPubkey) {
		t.Fatal("0x-prefixed pubkey was not loaded")
	}
	// hex и npub одного ключа нормализуются и считаются одним pubkey
	if !blacklist.IsPubkeyBlocked(npubKey) {
		t.Fatal("npub key was not recognized as equivalent pubkey")
	}
	if blacklist.IsPubkeyBlocked(invalid) {
		t.Fatal("invalid line was loaded as a pubkey")
	}

	hashes := blacklist.GetAllBlockedFileHashes()
	if len(hashes) != 1 || hashes[0] != fileHash {
		t.Fatalf("blocked file hashes = %v", hashes)
	}
}

func TestBlacklistLoadMissingFile(t *testing.T) {
	setupBlacklistTest(t)

	blacklist := NewBlacklist()
	blacklist.AddFileHash("0123456789abcdef")

	path := filepath.Join(t.TempDir(), "does-not-exist.txt")
	if err := blacklist.LoadFromFile(path); err != nil {
		t.Fatalf("missing blacklist file must not be an error: %v", err)
	}
	if len(blacklist.GetAllBlockedFileHashes()) != 0 {
		t.Fatal("missing blacklist file must reset the list")
	}
}

func TestBlacklistSaveAndLoadRoundTrip(t *testing.T) {
	setupBlacklistTest(t)

	fileHash := "fedcba9876543210"
	hexPubkey := strings.Repeat("c", 64)
	hexPubkey2 := strings.Repeat("d", 64)
	npubKey2, err := nip19.EncodePublicKey(hexPubkey2)
	if err != nil {
		t.Fatal(err)
	}

	blacklist := NewBlacklist()
	if !blacklist.AddFileHash(fileHash) {
		t.Fatal("valid file hash was not added")
	}
	if !blacklist.AddPubkey(hexPubkey) {
		t.Fatal("valid hex pubkey was not added")
	}
	if !blacklist.AddPubkey(npubKey2) {
		t.Fatal("valid npub key was not added")
	}

	path := filepath.Join(t.TempDir(), "blacklist.txt")
	if err := blacklist.SaveToFile(path); err != nil {
		t.Fatal(err)
	}

	loaded := NewBlacklist()
	if err := loaded.LoadFromFile(path); err != nil {
		t.Fatal(err)
	}

	if !loaded.IsFileHashBlocked(fileHash) {
		t.Fatal("file hash was lost during round trip")
	}
	if !loaded.IsPubkeyBlocked(hexPubkey) {
		t.Fatal("hex pubkey was lost during round trip")
	}
	if !loaded.IsPubkeyBlocked(hexPubkey2) || !loaded.IsPubkeyBlocked(npubKey2) {
		t.Fatal("npub key was lost during round trip")
	}
}

func TestBlacklistConcurrentAccess(t *testing.T) {
	setupBlacklistTest(t)

	blacklist := NewBlacklist()

	const workers = 32
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()

			hash := fmt.Sprintf("%016x", i)
			pubkey := fmt.Sprintf("%064x", i)

			blacklist.AddFileHash(hash)
			blacklist.AddPubkey(pubkey)

			if !blacklist.IsFileHashBlocked(hash) {
				t.Errorf("file hash %s is not blocked", hash)
			}
			if !blacklist.IsPubkeyBlocked(pubkey) {
				t.Errorf("pubkey %s is not blocked", pubkey)
			}
			_ = blacklist.GetAllBlockedFileHashes()
		}(i)
	}
	wg.Wait()

	if got := len(blacklist.GetAllBlockedFileHashes()); got != workers {
		t.Fatalf("blocked file hashes = %d, want %d", got, workers)
	}
}

func TestIsPubkeyEntry(t *testing.T) {
	validNpub, err := nip19.EncodePublicKey(strings.Repeat("a", 64))
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name  string
		value string
		want  bool
	}{
		{name: "npub", value: validNpub, want: true},
		{name: "hex", value: strings.Repeat("a", 64), want: true},
		{name: "upper hex", value: strings.Repeat("A", 64), want: true},
		{name: "0x hex", value: "0x" + strings.Repeat("b", 64), want: true},
		{name: "0X hex", value: "0X" + strings.Repeat("b", 64), want: true},
		{name: "invalid npub", value: "npub1" + strings.Repeat("q", 58), want: false},
		{name: "too short", value: strings.Repeat("a", 63), want: false},
		{name: "not hex", value: strings.Repeat("z", 64), want: false},
		{name: "empty", value: "", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isPubkeyEntry(tt.value); got != tt.want {
				t.Fatalf("isPubkeyEntry(%q) = %v, want %v", tt.value, got, tt.want)
			}
		})
	}
}

func TestBlacklistRejectsInvalidEntries(t *testing.T) {
	setupBlacklistTest(t)

	bl := NewBlacklist()
	if bl.AddFileHash("not-a-hash") {
		t.Fatal("invalid file hash must be rejected")
	}
	if bl.AddFileHash("0123456789abcdeg") { // 'g' not hex
		t.Fatal("non-hex file hash must be rejected")
	}
	if bl.AddPubkey("invalid-pubkey") {
		t.Fatal("invalid pubkey must be rejected")
	}
	if bl.AddPubkey("npub1invalid") {
		t.Fatal("invalid npub must be rejected")
	}
	if len(bl.GetAllBlockedFileHashes()) != 0 {
		t.Fatal("no file hashes should be stored")
	}
}
