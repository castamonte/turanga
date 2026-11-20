package i2p

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"turanga/config"

	i2pkeys "github.com/go-i2p/i2pkeys"
)

// fakeSAM/fakeStreamSession are in-process stubs for the parts of the SAM
// bridge used by StartTunnel. They let the tunnel lifecycle be tested without
// a running i2pd.
type fakeSAM struct {
	mu             sync.Mutex
	keys           i2pkeys.I2PKeys
	keysErr        error
	sessionErr     error
	session        *fakeStreamSession
	connections    int
	closed         int
	newKeysCalls   int
	streamSessions []string
}

func (f *fakeSAM) NewKeys(_ ...string) (i2pkeys.I2PKeys, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.newKeysCalls++
	return f.keys, f.keysErr
}

func (f *fakeSAM) NewStreamSession(id string, _ i2pkeys.I2PKeys, _ []string) (samStreamSession, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.streamSessions = append(f.streamSessions, id)
	if f.sessionErr != nil {
		return nil, f.sessionErr
	}
	if f.session == nil {
		f.session = &fakeStreamSession{}
	}
	return f.session, nil
}

func (f *fakeSAM) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed++
	return nil
}

func (f *fakeSAM) stats() (newKeys, closed int, sessions []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.newKeysCalls, f.closed, append([]string(nil), f.streamSessions...)
}

type fakeStreamSession struct {
	mu        sync.Mutex
	listenErr error
	listener  net.Listener
	listen    int
	closed    int
}

func (s *fakeStreamSession) Listen() (net.Listener, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.listen++
	if s.listenErr != nil {
		return nil, s.listenErr
	}
	if s.listener == nil {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return nil, err
		}
		s.listener = ln
	}
	return s.listener, nil
}

func (s *fakeStreamSession) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed++
	if s.listener != nil {
		s.listener.Close()
	}
	return nil
}

func (s *fakeStreamSession) stats() (listen, closed int, addr string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.listener != nil {
		addr = s.listener.Addr().String()
	}
	return s.listen, s.closed, addr
}

func testTunnelKeys(t *testing.T) i2pkeys.I2PKeys {
	t.Helper()
	keys := i2pkeys.NewKeys(i2pkeys.I2PAddr(strings.Repeat("A", 516)), "test-private-keys")
	if addr := keys.Addr().Base32(); !strings.HasSuffix(addr, ".b32.i2p") {
		t.Fatalf("test key address = %q, want .b32.i2p", addr)
	}
	return keys
}

func configWithTunnelKeys(t *testing.T, keys i2pkeys.I2PKeys) *config.Config {
	t.Helper()
	cfg := config.DefaultConfig()
	var buf strings.Builder
	if err := i2pkeys.StoreKeysIncompat(keys, &buf); err != nil {
		t.Fatalf("StoreKeysIncompat: %v", err)
	}
	cfg.SetI2PKeys(buf.String())
	return cfg
}

func waitForTunnelState(t *testing.T, c *Client, want string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if state, _, _ := c.GetStatus(); state == want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	state, addr, msg := c.GetStatus()
	t.Fatalf("tunnel state = %q (%q, %q), want %q", state, addr, msg, want)
}

func waitForResult(t *testing.T, ch <-chan error) error {
	t.Helper()
	select {
	case err := <-ch:
		return err
	case <-time.After(3 * time.Second):
		t.Fatal("StartTunnel did not return in time")
		return nil
	}
}

func TestStartTunnelWithFakeSAM(t *testing.T) {
	keys := testTunnelKeys(t)
	cfg := configWithTunnelKeys(t, keys)
	fake := &fakeSAM{}
	session := &fakeStreamSession{}
	fake.session = session

	c := NewClient("127.0.0.1:7656", "Turanga", 8698, cfg)
	c.connectSAM = func(addr string) (samAPI, error) {
		fake.mu.Lock()
		fake.connections++
		fake.mu.Unlock()
		if addr != "127.0.0.1:7656" {
			return nil, fmt.Errorf("unexpected SAM address %q", addr)
		}
		return fake, nil
	}
	c.SetHandler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, "from i2p tunnel")
	}))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := make(chan error, 1)
	go func() { errCh <- c.StartTunnel(ctx) }()

	waitForTunnelState(t, c, TunnelStateReady)

	state, addr, msg := c.GetStatus()
	if state != TunnelStateReady || msg != "" {
		t.Fatalf("status = (%q, %q), want ready without error", state, msg)
	}
	if want := keys.Addr().Base32(); addr != want {
		t.Fatalf("address = %q, want %q", addr, want)
	}
	if got, err := c.GetTunnelAddress(); err != nil || got != addr {
		t.Fatalf("GetTunnelAddress = (%q, %v), want %q", got, err, addr)
	}
	if !c.IsAvailable() {
		t.Fatal("tunnel must be available when ready")
	}
	if info, err := c.GetTunnelInfo(); err != nil || info.Address != addr || info.Port != 8698 {
		t.Fatalf("GetTunnelInfo = (%+v, %v)", info, err)
	}

	m := c.GetMetrics()
	if m.StartAttempts != 1 || m.SuccessfulStarts != 1 || m.Restarts != 0 || m.Failures != 0 {
		t.Fatalf("metrics after start = %+v", m)
	}
	if m.LastStartAttemptAt == 0 || m.LastReadyAt == 0 {
		t.Fatalf("timestamps not recorded: %+v", m)
	}

	// The HTTP server must actually serve the injected handler over the
	// listener that the fake SAM session handed to the tunnel.
	_, _, listenAddr := session.stats()
	resp, err := http.Get("http://" + listenAddr + "/")
	if err != nil {
		t.Fatalf("GET over tunnel listener: %v", err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	if resp.StatusCode != http.StatusOK || string(body) != "from i2p tunnel" {
		t.Fatalf("response = %d %q", resp.StatusCode, body)
	}

	newKeys, closed, sessions := fake.stats()
	if newKeys != 0 {
		t.Fatalf("NewKeys called %d times, want 0 for stored keys", newKeys)
	}
	if len(sessions) != 1 || sessions[0] != c.GetTunnelName() {
		t.Fatalf("stream sessions = %v, want [%s]", sessions, c.GetTunnelName())
	}
	if closed != 0 {
		t.Fatalf("SAM client closed before stop: %d", closed)
	}

	cancel()
	if err := waitForResult(t, errCh); err != nil {
		t.Fatalf("StartTunnel after cancel: %v", err)
	}
	waitForTunnelState(t, c, TunnelStateIdle)

	listen, sessionClosed, _ := session.stats()
	if listen != 1 || sessionClosed == 0 {
		t.Fatalf("session stats after stop: listen=%d closed=%d", listen, sessionClosed)
	}
	_, closed, _ = fake.stats()
	if closed != 1 {
		t.Fatalf("SAM client closed %d times, want 1", closed)
	}
	if _, err := c.GetTunnelAddress(); err == nil {
		t.Fatal("tunnel address must not be available after stop")
	}
	if m := c.GetMetrics(); m.LastStopAt == 0 {
		t.Fatal("stop timestamp not recorded")
	}

	// Repeated stop must be a no-op.
	c.StopTunnel()
	c.StopTunnel()
	_, closed, _ = fake.stats()
	if closed != 1 {
		t.Fatalf("repeated StopTunnel closed SAM %d times, want 1", closed)
	}
}

func TestStartTunnelErrorsWithFakeSAM(t *testing.T) {
	keys := testTunnelKeys(t)

	t.Run("sam_unavailable", func(t *testing.T) {
		c := NewClient("127.0.0.1:7656", "Turanga", 8698, configWithTunnelKeys(t, keys))
		samErr := errors.New("no sam bridge")
		c.connectSAM = func(string) (samAPI, error) { return nil, samErr }

		err := c.StartTunnel(context.Background())
		var unavailable *ErrI2PNotAvailable
		if !errors.As(err, &unavailable) || !errors.Is(err, samErr) {
			t.Fatalf("error = %v, want ErrI2PNotAvailable wrapping %v", err, samErr)
		}
		if state, _, msg := c.GetStatus(); state != TunnelStateError || !strings.Contains(msg, "no sam bridge") {
			t.Fatalf("status = (%q, %q)", state, msg)
		}
		m := c.GetMetrics()
		if m.StartAttempts != 1 || m.SuccessfulStarts != 0 || m.LastStartAttemptAt == 0 {
			t.Fatalf("metrics = %+v", m)
		}
	})

	t.Run("context_cancelled_before_connect", func(t *testing.T) {
		c := NewClient("127.0.0.1:7656", "Turanga", 8698, configWithTunnelKeys(t, keys))
		called := false
		c.connectSAM = func(string) (samAPI, error) {
			called = true
			return &fakeSAM{}, nil
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		if err := c.StartTunnel(ctx); !errors.Is(err, context.Canceled) {
			t.Fatalf("error = %v, want context.Canceled", err)
		}
		if called {
			t.Fatal("SAM must not be contacted after context cancellation")
		}
	})

	t.Run("new_keys_failure", func(t *testing.T) {
		fake := &fakeSAM{keysErr: errors.New("key generation failed")}
		c := NewClient("127.0.0.1:7656", "Turanga", 8698, config.DefaultConfig())
		c.connectSAM = func(string) (samAPI, error) { return fake, nil }

		err := c.StartTunnel(context.Background())
		var unavailable *ErrI2PNotAvailable
		if !errors.As(err, &unavailable) {
			t.Fatalf("error = %v, want ErrI2PNotAvailable", err)
		}
		if _, closed, _ := fake.stats(); closed != 1 {
			t.Fatalf("SAM client closed %d times, want 1", closed)
		}
	})

	t.Run("stream_session_failure", func(t *testing.T) {
		fake := &fakeSAM{sessionErr: errors.New("session rejected")}
		c := NewClient("127.0.0.1:7656", "Turanga", 8698, configWithTunnelKeys(t, keys))
		c.connectSAM = func(string) (samAPI, error) { return fake, nil }

		err := c.StartTunnel(context.Background())
		var unavailable *ErrI2PNotAvailable
		if !errors.As(err, &unavailable) || !strings.Contains(err.Error(), "session rejected") {
			t.Fatalf("error = %v, want wrapped session failure", err)
		}
		if _, closed, _ := fake.stats(); closed != 1 {
			t.Fatalf("SAM client closed %d times, want 1", closed)
		}
		if c.IsAvailable() {
			t.Fatal("tunnel must not be available after session failure")
		}
	})

	t.Run("listener_failure", func(t *testing.T) {
		session := &fakeStreamSession{listenErr: errors.New("listen failed")}
		fake := &fakeSAM{session: session}
		c := NewClient("127.0.0.1:7656", "Turanga", 8698, configWithTunnelKeys(t, keys))
		c.connectSAM = func(string) (samAPI, error) { return fake, nil }

		err := c.StartTunnel(context.Background())
		var unavailable *ErrI2PNotAvailable
		if !errors.As(err, &unavailable) || !strings.Contains(err.Error(), "listen failed") {
			t.Fatalf("error = %v, want wrapped listener failure", err)
		}
		listen, sessionClosed, _ := session.stats()
		if listen != 1 || sessionClosed == 0 {
			t.Fatalf("session stats: listen=%d closed=%d", listen, sessionClosed)
		}
		if _, closed, _ := fake.stats(); closed != 1 {
			t.Fatalf("SAM client closed %d times, want 1", closed)
		}
	})
}
