package logx

import (
	"bytes"
	"log"
	"strings"
	"testing"

	"turanga/config"
)

func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	oldOut := log.Writer()
	oldFlags := log.Flags()
	log.SetOutput(&buf)
	log.SetFlags(0)
	t.Cleanup(func() {
		log.SetOutput(oldOut)
		log.SetFlags(oldFlags)
	})
	return &buf
}

func TestDebugfWith(t *testing.T) {
	buf := captureLog(t)

	DebugfWith(false, "скрытое сообщение %d", 1)
	if buf.Len() != 0 {
		t.Fatalf("debug=false should not log: %q", buf.String())
	}

	DebugfWith(true, "видимое сообщение %d", 2)
	if got := buf.String(); !strings.Contains(got, "[DEBUG] видимое сообщение 2") {
		t.Fatalf("missing [DEBUG] prefix and message: %q", got)
	}
}

func TestDebugfUsesGlobalConfig(t *testing.T) {
	buf := captureLog(t)

	cfg := config.DefaultConfig()
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(nil) })

	Debugf("скрытое сообщение")
	if buf.Len() != 0 {
		t.Fatalf("debug=false should not log: %q", buf.String())
	}

	cfg.Debug = true
	Debugf("видимое сообщение")
	if got := buf.String(); !strings.Contains(got, "[DEBUG] видимое сообщение") {
		t.Fatalf("missing [DEBUG] prefix and message: %q", got)
	}
}
