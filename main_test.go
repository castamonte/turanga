package main

import (
	"bytes"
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
