package main

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPrintUsage(t *testing.T) {
	var buf bytes.Buffer
	printUsage(&buf)
	out := buf.String()

	want := []string{
		"OPDS-библиотека",
		"-V, --version",
		"-h, --help",
	}
	for _, s := range want {
		if !strings.Contains(out, s) {
			t.Errorf("справка не содержит %q:\n%s", s, out)
		}
	}
}

func TestSetupFileLogging(t *testing.T) {
	oldWriter, oldFlags := log.Writer(), log.Flags()

	dir := t.TempDir()
	logPath := filepath.Join(dir, logFileName)
	oldPath := filepath.Join(dir, oldLogFileName)
	if err := os.WriteFile(logPath, []byte("previous\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(oldPath, []byte("stale\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	file, err := setupFileLogging(dir)
	if err != nil {
		t.Fatalf("setupFileLogging: %v", err)
	}
	t.Cleanup(func() { _ = file.Close() })
	t.Cleanup(func() {
		log.SetOutput(oldWriter)
		log.SetFlags(oldFlags)
	})

	log.Printf("тестовое сообщение")

	oldContent, err := os.ReadFile(oldPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(oldContent) != "previous\n" {
		t.Fatalf("turanga.log.old = %q, want previous log", oldContent)
	}

	content, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"тестовое сообщение", "main_test.go:"} {
		if !strings.Contains(string(content), want) {
			t.Fatalf("turanga.log missing %q:\n%s", want, content)
		}
	}
	if flags := log.Flags(); flags&log.Lmicroseconds == 0 || flags&log.Lshortfile == 0 {
		t.Fatalf("log flags = %b, want microseconds and shortfile", flags)
	}
}

func TestSetupFileLoggingOpenError(t *testing.T) {
	oldWriter, oldFlags := log.Writer(), log.Flags()
	t.Cleanup(func() {
		log.SetOutput(oldWriter)
		log.SetFlags(oldFlags)
	})

	missing := filepath.Join(t.TempDir(), "missing")
	file, err := setupFileLogging(missing)
	if err == nil {
		if file != nil {
			_ = file.Close()
		}
		t.Fatal("expected error when log directory does not exist")
	}
	if file != nil {
		_ = file.Close()
		t.Fatal("file must be nil on error")
	}
	if flags := log.Flags(); flags != oldFlags {
		t.Fatalf("log flags = %b, want unchanged %b", flags, oldFlags)
	}
	if _, err := os.Stat(filepath.Join(missing, logFileName)); !os.IsNotExist(err) {
		t.Fatalf("log file was created in a missing directory: %v", err)
	}
}
