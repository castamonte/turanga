package nostr

import (
	"context"

	gonostr "github.com/nbd-wtf/go-nostr"
)

// relayConnection is the subset of a go-nostr relay used by this package.
// Keeping it as an interface allows tests to replace real network relays
// with in-process fakes.
type relayConnection interface {
	Publish(ctx context.Context, event gonostr.Event) error
	Subscribe(ctx context.Context, filters gonostr.Filters, opts ...gonostr.SubscriptionOption) (*gonostr.Subscription, error)
	Close() error
}

type relayConnector func(ctx context.Context, url string, opts ...gonostr.RelayOption) (relayConnection, error)

// connectRelay is the single seam used for all relay connections. Tests may
// temporarily replace it; production always connects to real relays.
var connectRelay relayConnector = func(ctx context.Context, url string, opts ...gonostr.RelayOption) (relayConnection, error) {
	return gonostr.RelayConnect(ctx, url, opts...)
}
