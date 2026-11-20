package nostr

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"turanga/config"

	_ "github.com/mattn/go-sqlite3"
	gonostr "github.com/nbd-wtf/go-nostr"
)

const fakeRelayURL = "wss://relay.damus.io"

type fakeRelay struct {
	mu            sync.Mutex
	url           string
	published     []gonostr.Event
	publishErr    error
	subscribeErr  error
	subscriptions []*gonostr.Subscription
	filters       []gonostr.Filters
	closed        int
}

func (f *fakeRelay) Publish(_ context.Context, event gonostr.Event) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.publishErr != nil {
		return f.publishErr
	}
	f.published = append(f.published, event)
	return nil
}

func (f *fakeRelay) Subscribe(ctx context.Context, filters gonostr.Filters, opts ...gonostr.SubscriptionOption) (*gonostr.Subscription, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.subscribeErr != nil {
		return nil, f.subscribeErr
	}
	// PrepareSubscription creates a real subscription (with cancellable
	// context and channels) but does not open a websocket connection.
	sub := gonostr.NewRelay(ctx, f.url).PrepareSubscription(ctx, filters, opts...)
	f.subscriptions = append(f.subscriptions, sub)
	f.filters = append(f.filters, filters)
	return sub, nil
}

func (f *fakeRelay) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed++
	return nil
}

func (f *fakeRelay) snapshot() (published []gonostr.Event, subscriptions int, filters []gonostr.Filters, closed int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]gonostr.Event(nil), f.published...), len(f.subscriptions), append([]gonostr.Filters(nil), f.filters...), f.closed
}

// installFakeRelays replaces the relay connector for the duration of the test.
func installFakeRelays(t *testing.T, connector relayConnector) {
	t.Helper()
	previous := connectRelay
	connectRelay = connector
	t.Cleanup(func() { connectRelay = previous })
}

func newNostrTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "nostr.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })

	schema := `
		CREATE TABLE books (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			title TEXT, title_lower TEXT, series TEXT, series_lower TEXT,
			series_number TEXT, file_type TEXT, file_hash TEXT, file_size INTEGER,
			file_url TEXT, isbn TEXT
		);
		CREATE TABLE authors (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			full_name TEXT UNIQUE, full_name_lower TEXT, last_name_lower TEXT
		);
		CREATE TABLE book_authors (
			book_id INTEGER, author_id INTEGER,
			UNIQUE(book_id, author_id)
		);
		CREATE TABLE nostr_book_requests (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			event_id TEXT UNIQUE NOT NULL, pubkey TEXT NOT NULL,
			author TEXT, series TEXT, title TEXT, file_hash TEXT, isbn TEXT,
			created_at INTEGER NOT NULL,
			processed BOOLEAN NOT NULL DEFAULT FALSE,
			sent BOOLEAN NOT NULL DEFAULT FALSE
		);
		CREATE TABLE nostr_request_books (
			request_id INTEGER NOT NULL, book_id INTEGER NOT NULL, file_hash TEXT,
			UNIQUE(request_id, book_id)
		);
		CREATE TABLE nostr_received_responses (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			event_id TEXT UNIQUE NOT NULL, responder_pubkey TEXT NOT NULL,
			request_event_id TEXT NOT NULL, received_at INTEGER NOT NULL,
			content TEXT NOT NULL, processed BOOLEAN NOT NULL DEFAULT FALSE
		);
		CREATE TABLE nostr_response_books (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			response_id INTEGER NOT NULL, book_id INTEGER,
			title TEXT NOT NULL, authors TEXT NOT NULL, series TEXT,
			series_number TEXT, file_type TEXT NOT NULL, file_hash TEXT,
			file_size INTEGER, raw_data TEXT NOT NULL, i2p_address TEXT
		);
		CREATE TABLE friends (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			pubkey TEXT UNIQUE NOT NULL, name TEXT,
			download_count INTEGER DEFAULT 0,
			last_download_at INTEGER, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL
		);
	`
	if _, err := db.Exec(schema); err != nil {
		t.Fatalf("create schema: %v", err)
	}
	return db
}

func newNostrTestClient(t *testing.T, cfg *config.Config, db *sql.DB) *Client {
	t.Helper()
	privateKey := gonostr.GeneratePrivateKey()
	publicKey, err := gonostr.GetPublicKey(privateKey)
	if err != nil {
		t.Fatal(err)
	}
	return &Client{
		privateKey: privateKey,
		publicKey:  publicKey,
		enabled:    true,
		cfg:        cfg,
		db:         db,
		blacklist:  NewBlacklist(),
	}
}

func withGlobalConfig(t *testing.T, cfg *config.Config) {
	t.Helper()
	previous := config.GetConfig()
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(previous) })
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestPublishBookRequestEventWithFakeRelays(t *testing.T) {
	db := newNostrTestDB(t)
	cfg := config.DefaultConfig()
	cfg.NostrRelays = "wss://relay.test/one, wss://relay.test/two"
	withGlobalConfig(t, cfg)
	client := newNostrTestClient(t, cfg, db)

	relays := map[string]*fakeRelay{
		"wss://relay.test/one": {},
		"wss://relay.test/two": {},
	}
	var mu sync.Mutex
	var connected []string
	installFakeRelays(t, func(_ context.Context, url string, _ ...gonostr.RelayOption) (relayConnection, error) {
		mu.Lock()
		connected = append(connected, url)
		mu.Unlock()
		relay, ok := relays[url]
		if !ok {
			return nil, fmt.Errorf("unexpected relay %q", url)
		}
		return relay, nil
	})

	if err := client.PublishBookRequestEvent(context.Background(), "Толстой", "", "Война и мир", "", ""); err != nil {
		t.Fatalf("PublishBookRequestEvent: %v", err)
	}

	mu.Lock()
	gotConnected := append([]string(nil), connected...)
	mu.Unlock()
	if len(gotConnected) != 2 {
		t.Fatalf("connected relays = %v, want both configured relays", gotConnected)
	}

	for url, relay := range relays {
		published, _, _, closed := relay.snapshot()
		if len(published) != 1 {
			t.Fatalf("relay %s: published %d events, want 1", url, len(published))
		}
		event := published[0]
		if event.Kind != 8698 || event.PubKey != client.GetPublicKey() {
			t.Fatalf("relay %s: event kind=%d pubkey=%q", url, event.Kind, event.PubKey)
		}
		if ok, err := event.CheckSignature(); !ok || err != nil {
			t.Fatalf("relay %s: invalid signature: %v", url, err)
		}
		foundRequestTag := false
		for _, tag := range event.Tags {
			if len(tag) >= 2 && tag[0] == "t" && tag[1] == "Request" {
				foundRequestTag = true
			}
		}
		if !foundRequestTag {
			t.Fatalf("relay %s: missing Request tag: %v", url, event.Tags)
		}
		var content BookRequestEventContent
		if err := json.Unmarshal([]byte(event.Content), &content); err != nil {
			t.Fatalf("relay %s: unmarshal content: %v", url, err)
		}
		if content.Author != "Толстой" || content.Title != "Война и мир" {
			t.Fatalf("relay %s: content = %+v", url, content)
		}
		if closed != 1 {
			t.Fatalf("relay %s: closed %d times, want 1", url, closed)
		}
	}

	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM nostr_book_requests").Scan(&count); err != nil || count != 1 {
		t.Fatalf("saved requests = %d, err = %v", count, err)
	}
}

func TestPublishBookRequestEventAllRelaysFail(t *testing.T) {
	db := newNostrTestDB(t)
	cfg := config.DefaultConfig()
	cfg.NostrRelays = "wss://relay.test/fail"
	withGlobalConfig(t, cfg)
	client := newNostrTestClient(t, cfg, db)

	fake := &fakeRelay{publishErr: errors.New("relay rejected event")}
	installFakeRelays(t, func(context.Context, string, ...gonostr.RelayOption) (relayConnection, error) {
		return fake, nil
	})

	if err := client.PublishBookRequestEvent(context.Background(), "", "", "Тестовая книга", "", ""); err == nil {
		t.Fatal("expected error when publishing to all relays fails")
	}
	// The request is still persisted before publishing, so it can be retried.
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM nostr_book_requests").Scan(&count); err != nil || count != 1 {
		t.Fatalf("saved requests = %d, err = %v", count, err)
	}
}

func TestSendResponsePublishesThroughFakeRelay(t *testing.T) {
	db := newNostrTestDB(t)
	cfg := config.DefaultConfig()
	cfg.NostrRelays = "wss://relay.test/one"
	withGlobalConfig(t, cfg)
	client := newNostrTestClient(t, cfg, db)

	if _, err := db.Exec(`
		INSERT INTO books (id, title, title_lower, series, series_number, file_type, file_hash, file_size, file_url)
		VALUES (1, 'Книга', 'книга', 'Серия', '1', 'epub', '0123456789abcdef', 42, '/tmp/book.epub')
	`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`
		INSERT INTO authors (id, full_name) VALUES (1, 'Автор');
		INSERT INTO book_authors (book_id, author_id) VALUES (1, 1);
	`); err != nil {
		t.Fatal(err)
	}
	const requestEventID = "abcdef0123456789"
	const requester = "requester-pubkey"
	if _, err := db.Exec(`
		INSERT INTO nostr_book_requests (event_id, pubkey, title, created_at, processed, sent)
		VALUES (?, ?, 'Книга', ?, 1, 0)
	`, requestEventID, requester, time.Now().Unix()); err != nil {
		t.Fatal(err)
	}

	fake := &fakeRelay{}
	installFakeRelays(t, func(context.Context, string, ...gonostr.RelayOption) (relayConnection, error) {
		return fake, nil
	})

	sm := NewSubscriptionManager(client, cfg, db, nil)
	sm.sendResponse(requester, []int64{1}, requestEventID)

	published, _, _, closed := fake.snapshot()
	if len(published) != 1 {
		t.Fatalf("published %d events, want 1", len(published))
	}
	event := published[0]
	if event.Kind != 8699 {
		t.Fatalf("response kind = %d, want 8699", event.Kind)
	}
	if ok, err := event.CheckSignature(); !ok || err != nil {
		t.Fatalf("invalid response signature: %v", err)
	}
	wantTags := map[string]string{"e": requestEventID, "p": requester, "t": "Response"}
	for key, want := range wantTags {
		found := false
		for _, tag := range event.Tags {
			if len(tag) >= 2 && tag[0] == key && tag[1] == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("missing tag %s=%s in %v", key, want, event.Tags)
		}
	}
	var books []BookResponseData
	if err := json.Unmarshal([]byte(event.Content), &books); err != nil {
		t.Fatal(err)
	}
	if len(books) != 1 || books[0].FileHash != "0123456789abcdef" || books[0].I2PAddress != "" {
		t.Fatalf("response books = %+v", books)
	}
	if closed != 1 {
		t.Fatalf("relay closed %d times, want 1", closed)
	}

	var sent bool
	if err := db.QueryRow("SELECT sent FROM nostr_book_requests WHERE event_id = ?", requestEventID).Scan(&sent); err != nil || !sent {
		t.Fatalf("request sent flag = %v, err = %v", sent, err)
	}
}

func TestSubscriptionWithFakeRelayDispatchesRequestsAndResponses(t *testing.T) {
	const subscriptionRelayURL = "wss://relay.test/subscriptions"

	db := newNostrTestDB(t)
	cfg := config.DefaultConfig()
	cfg.NostrRelays = subscriptionRelayURL
	withGlobalConfig(t, cfg)
	client := newNostrTestClient(t, cfg, db)

	relays := map[string]*fakeRelay{
		subscriptionRelayURL: {},
	}
	var mu sync.Mutex
	var connected []string
	installFakeRelays(t, func(_ context.Context, url string, _ ...gonostr.RelayOption) (relayConnection, error) {
		mu.Lock()
		connected = append(connected, url)
		mu.Unlock()
		relay, ok := relays[url]
		if !ok {
			return nil, fmt.Errorf("unexpected relay %q", url)
		}
		return relay, nil
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sm := NewSubscriptionManager(client, cfg, db, nil)
	stop, err := sm.Start(ctx)
	if err != nil || stop == nil {
		t.Fatalf("Start = (%v, %v)", stop, err)
	}
	defer func() {
		close(stop)
		cancel()
		sm.Wait()
	}()

	const relayURL = subscriptionRelayURL
	var sub *gonostr.Subscription
	waitFor(t, "relay subscription", func() bool {
		relay := relays[relayURL]
		relay.mu.Lock()
		defer relay.mu.Unlock()
		if len(relay.subscriptions) == 0 || len(relay.filters) == 0 {
			return false
		}
		sub = relay.subscriptions[0]
		filters := relay.filters[0]
		return len(filters) == 1 && len(filters[0].Kinds) == 2
	})

	mu.Lock()
	gotConnected := append([]string(nil), connected...)
	mu.Unlock()
	if len(gotConnected) != 1 || gotConnected[0] != subscriptionRelayURL {
		t.Fatalf("connected relays = %v, want only %s", gotConnected, subscriptionRelayURL)
	}

	// Incoming request (kind 8698) must be persisted.
	requestContent, err := json.Marshal(BookRequestEventContent{Author: "Толстой", Source: "test"})
	if err != nil {
		t.Fatal(err)
	}
	requestEvent := &gonostr.Event{
		ID:        "request-event-1",
		PubKey:    "foreign-pubkey",
		Kind:      8698,
		CreatedAt: gonostr.Timestamp(time.Now().Unix()),
		Content:   string(requestContent),
	}
	select {
	case sub.Events <- requestEvent:
	case <-time.After(3 * time.Second):
		t.Fatal("subscription did not accept request event")
	}
	waitFor(t, "incoming request in DB", func() bool {
		var count int
		db.QueryRow("SELECT COUNT(*) FROM nostr_book_requests WHERE event_id = ?", requestEvent.ID).Scan(&count)
		return count == 1
	})

	// Incoming response (kind 8699) with a valid book must be persisted too.
	books := []BookResponseData{{
		Title:      "Книга",
		Authors:    []string{"Автор"},
		FileType:   "fb2",
		FileHash:   "0123456789abcdef",
		FileSize:   42,
		I2PAddress: "http://abcdefghijklmnopqrstuvwxyz234567abcdefghijklmnopqrst.b32.i2p/file.fb2",
	}}
	responseContent, err := json.Marshal(books)
	if err != nil {
		t.Fatal(err)
	}
	responseEvent := &gonostr.Event{
		ID:        "response-event-1",
		PubKey:    "responder-pubkey",
		Kind:      8699,
		CreatedAt: gonostr.Timestamp(time.Now().Unix()),
		Content:   string(responseContent),
		Tags:      gonostr.Tags{{"e", "our-request-event"}},
	}
	select {
	case sub.Events <- responseEvent:
	case <-time.After(3 * time.Second):
		t.Fatal("subscription did not accept response event")
	}
	waitFor(t, "incoming response in DB", func() bool {
		var count int
		db.QueryRow("SELECT COUNT(*) FROM nostr_received_responses WHERE event_id = ?", responseEvent.ID).Scan(&count)
		return count == 1
	})
	var savedBooks int
	if err := db.QueryRow("SELECT COUNT(*) FROM nostr_response_books WHERE file_hash = ?", books[0].FileHash).Scan(&savedBooks); err != nil || savedBooks != 1 {
		t.Fatalf("saved response books = %d, err = %v", savedBooks, err)
	}

	statuses := client.GetRelayStatuses()
	var found bool
	for _, status := range statuses {
		if status.URL == relayURL {
			found = true
			if status.Status != "connected" {
				t.Fatalf("relay status = %q, want connected", status.Status)
			}
			if status.LastEventKind != 8699 || status.LastEventAt == 0 {
				t.Fatalf("relay event metrics = %+v", status)
			}
		}
	}
	if !found {
		t.Fatalf("no status recorded for %s: %+v", relayURL, statuses)
	}
}

func TestSubscriptionReconnectsWithFakeRelays(t *testing.T) {
	db := newNostrTestDB(t)
	cfg := config.DefaultConfig()
	cfg.NostrRelays = "wss://relay.damus.io, wss://relay.primal.net"
	withGlobalConfig(t, cfg)
	client := newNostrTestClient(t, cfg, db)

	var mu sync.Mutex
	relays := map[string][]*fakeRelay{}
	installFakeRelays(t, func(_ context.Context, url string, _ ...gonostr.RelayOption) (relayConnection, error) {
		mu.Lock()
		defer mu.Unlock()
		relay := &fakeRelay{}
		relays[url] = append(relays[url], relay)
		return relay, nil
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sm := NewSubscriptionManager(client, cfg, db, nil)
	stop, err := sm.Start(ctx)
	if err != nil || stop == nil {
		t.Fatalf("Start = (%v, %v)", stop, err)
	}
	defer func() {
		close(stop)
		cancel()
		sm.Wait()
	}()

	waitFor(t, "first subscription", func() bool {
		mu.Lock()
		defer mu.Unlock()
		list := relays[fakeRelayURL]
		if len(list) == 0 {
			return false
		}
		list[0].mu.Lock()
		defer list[0].mu.Unlock()
		return len(list[0].subscriptions) > 0
	})

	mu.Lock()
	first := relays[fakeRelayURL][0]
	first.mu.Lock()
	firstSub := first.subscriptions[0]
	first.mu.Unlock()
	mu.Unlock()

	// Unsubscribing closes the events channel from the subscription side,
	// simulating a lost relay connection; the manager must reconnect and
	// subscribe again.
	firstSub.Unsub()

	waitFor(t, "reconnected subscription", func() bool {
		mu.Lock()
		defer mu.Unlock()
		list := relays[fakeRelayURL]
		if len(list) < 2 {
			return false
		}
		list[1].mu.Lock()
		defer list[1].mu.Unlock()
		return len(list[1].subscriptions) > 0
	})

	mu.Lock()
	second := relays[fakeRelayURL][1]
	mu.Unlock()
	_, firstSubs, _, firstRelayClosed := first.snapshot()
	_, secondSubs, secondFilters, _ := second.snapshot()

	if firstSubs != 1 || firstRelayClosed == 0 {
		t.Fatalf("first connection: subscriptions=%d relay closed=%d", firstSubs, firstRelayClosed)
	}
	if secondSubs != 1 || len(secondFilters) != 1 {
		t.Fatalf("second connection: subscriptions=%d filters=%d", secondSubs, len(secondFilters))
	}
	statuses := client.GetRelayStatuses()
	for _, st := range statuses {
		if st.URL == fakeRelayURL && st.Reconnects == 0 {
			t.Fatalf("reconnect not recorded in relay status: %+v", st)
		}
	}
}

func TestFakeRelaySubscribeErrorDoesNotPanic(t *testing.T) {
	db := newNostrTestDB(t)
	cfg := config.DefaultConfig()
	cfg.NostrRelays = "wss://relay.damus.io, wss://relay.primal.net"
	withGlobalConfig(t, cfg)
	client := newNostrTestClient(t, cfg, db)

	installFakeRelays(t, func(context.Context, string, ...gonostr.RelayOption) (relayConnection, error) {
		return &fakeRelay{subscribeErr: errors.New("subscribe rejected")}, nil
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sm := NewSubscriptionManager(client, cfg, db, nil)
	stop, err := sm.Start(ctx)
	if err != nil || stop == nil {
		t.Fatalf("Start = (%v, %v)", stop, err)
	}
	waitFor(t, "reconnecting status after subscribe error", func() bool {
		for _, st := range client.GetRelayStatuses() {
			if strings.EqualFold(st.Status, "reconnecting") {
				return true
			}
		}
		return false
	})
	close(stop)
	cancel()
	sm.Wait()
}
