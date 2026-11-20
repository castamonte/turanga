package i2p

import (
	"errors"
	"net/http"
	"testing"

	"turanga/config"

	i2pkeys "github.com/go-i2p/i2pkeys"
	sam3_pkg "github.com/go-i2p/sam3"
)

func TestNewClientDefaults(t *testing.T) {
	cfg := config.DefaultConfig()
	c := NewClient("127.0.0.1:7656", "Turanga", 8698, cfg)
	if c == nil {
		t.Fatal("nil client")
	}
	if c.samAddr != "127.0.0.1:7656" {
		t.Fatalf("samAddr = %q", c.samAddr)
	}
	if c.localPort != 8698 {
		t.Fatalf("localPort = %d", c.localPort)
	}
	if c.cfg != cfg {
		t.Fatal("cfg not set")
	}
	if c.handler == nil {
		t.Fatal("handler must default to non-nil")
	}
	if c.state != TunnelStateIdle {
		t.Fatalf("state = %q, want %q", c.state, TunnelStateIdle)
	}
	if c.tunnelName == "" || c.tunnelName == "Turanga" {
		t.Fatalf("tunnelName = %q, want base name with suffix", c.tunnelName)
	}
	if got := c.GetTunnelName(); got != c.tunnelName {
		t.Fatalf("GetTunnelName() = %q", got)
	}
}

func TestSetBuildingState(t *testing.T) {
	c := NewClient("127.0.0.1:7656", "Turanga", 8698, config.DefaultConfig())
	c.lastError = "old"
	c.SetBuilding()
	state, addr, msg := c.GetStatus()
	if state != TunnelStateBuilding {
		t.Fatalf("state = %q", state)
	}
	if addr != "" || msg != "" {
		t.Fatalf("addr=%q msg=%q, want empty", addr, msg)
	}
}

func TestSetErrorState(t *testing.T) {
	c := NewClient("127.0.0.1:7656", "Turanga", 8698, config.DefaultConfig())
	c.SetError(errors.New("boom"))
	state, _, msg := c.GetStatus()
	if state != TunnelStateError {
		t.Fatalf("state = %q", state)
	}
	if msg != "boom" {
		t.Fatalf("msg = %q", msg)
	}

	c.SetError(&ErrI2PNotAvailable{cause: errors.New("dial")})
	state, _, msg = c.GetStatus()
	if state != TunnelStateError {
		t.Fatalf("state = %q", state)
	}
	if msg == "" {
		t.Fatal("expected message for unavailable SAM")
	}
}

func TestTunnelAddressAndInfo(t *testing.T) {
	c := NewClient("127.0.0.1:7656", "Turanga", 8698, config.DefaultConfig())

	if _, err := c.GetTunnelAddress(); err == nil {
		t.Fatal("expected error when tunnel not ready")
	}
	if _, err := c.GetTunnelInfo(); err == nil {
		t.Fatal("expected error when tunnel info unavailable")
	}

	const addr = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa.b32.i2p"
	c.mu.Lock()
	c.state = TunnelStateReady
	c.address = addr
	c.lastError = ""
	c.mu.Unlock()

	got, err := c.GetTunnelAddress()
	if err != nil {
		t.Fatalf("GetTunnelAddress: %v", err)
	}
	if got != addr {
		t.Fatalf("addr = %q", got)
	}

	info, err := c.GetTunnelInfo()
	if err != nil {
		t.Fatalf("GetTunnelInfo: %v", err)
	}
	if info.Address != addr || info.Name == "" || info.Type != "server" || info.Port != 8698 {
		t.Fatalf("info = %+v", info)
	}
	if info.Name != c.GetTunnelName() {
		t.Fatalf("info.Name = %q", info.Name)
	}
}

func TestIsValidI2PAddress(t *testing.T) {
	validB32 := "abcdefghijklmnopqrstuvwxyz234567abcdefghijklmnopqrst.b32.i2p"
	if !isValidI2PAddress(validB32) {
		t.Fatal("expected valid b32 address")
	}
	// Current implementation accepts any non-short .i2p suffix.
	if !isValidI2PAddress("example.i2p") {
		t.Fatal("expected .i2p suffix to be accepted by current validator")
	}
	for _, bad := range []string{
		"",
		"short.i2p",
		"a.b32.i2p",
		"example.com",
	} {
		if isValidI2PAddress(bad) {
			t.Fatalf("expected invalid: %q", bad)
		}
	}
}

func TestIsAvailableReflectsResources(t *testing.T) {
	// Reachable SAM port alone does not mean tunnel resources are ready.
	c := NewClient("127.0.0.1:1", "Turanga", 8698, config.DefaultConfig())
	if c.IsAvailable() {
		t.Fatal("client without tunnel resources must not be available")
	}

	// simulate fully initialized resources (nil checks only)
	c.mu.Lock()
	c.keys = &i2pkeys.I2PKeys{}
	c.address = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa.b32.i2p"
	c.streamSession = &sam3StreamSession{session: &sam3_pkg.StreamSession{}}
	c.samClient = &sam3Client{sam: &sam3_pkg.SAM{}}
	c.mu.Unlock()
	if !c.IsAvailable() {
		t.Fatal("client with all resources must be available")
	}
}

func TestSetHandler(t *testing.T) {
	c := NewClient("127.0.0.1:7656", "Turanga", 8698, config.DefaultConfig())
	h := http.NewServeMux()
	c.SetHandler(h)
	if c.handler != h {
		t.Fatal("handler was not set")
	}
	c.SetHandler(nil)
	if c.handler == nil {
		t.Fatal("nil handler must fall back to default mux")
	}
}

func TestErrorTypes(t *testing.T) {
	cause := errors.New("cause")
	err := &ErrI2PNotAvailable{cause: cause}
	if !errors.Is(err, cause) {
		t.Fatal("ErrI2PNotAvailable must unwrap cause")
	}
	if err.Error() == "" {
		t.Fatal("empty error string")
	}
	te := &ErrTunnelNotReady{msg: "not ready"}
	if te.Error() == "" {
		t.Fatal("empty tunnel not ready error")
	}
}

func TestGetMetricsInitial(t *testing.T) {
	c := NewClient("127.0.0.1:7656", "Turanga", 8698, config.DefaultConfig())
	m := c.GetMetrics()
	if m.State != TunnelStateIdle {
		t.Fatalf("state = %q", m.State)
	}
	if m.StartAttempts != 0 || m.SuccessfulStarts != 0 || m.Restarts != 0 || m.Failures != 0 {
		t.Fatalf("unexpected counters: %+v", m)
	}
}

func TestStopTunnelWithoutResources(t *testing.T) {
	c := NewClient("127.0.0.1:7656", "Turanga", 8698, config.DefaultConfig())
	c.SetBuilding()
	c.StopTunnel()
	m := c.GetMetrics()
	if m.State == TunnelStateReady {
		t.Fatalf("unexpected ready state after stop: %+v", m)
	}
	if m.LastStopAt == 0 {
		t.Fatal("expected last_stop_at to be set")
	}
}
