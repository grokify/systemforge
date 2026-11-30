// Package analytics reports a small, registered set of product events from
// the server. A [Sender] delivers them to an analytics service.
//
// It is built so that analytics can never hurt the product or leak personal
// data:
//
//   - Capture never blocks and never returns an error.
//   - Only registered events are sent, with only their registered
//     properties. Property names that look like personal data cannot be
//     registered, and long or non-scalar values are removed.
//   - People and organizations are sent as keyed hashes of their IDs
//     ([DistinctID], [OrganizationRef]), so analytics cannot be joined to
//     anything else without the key.
//
// An application declares its own events and adds them to [StandardEvents]
// with [MergeEvents].
package analytics

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"time"
)

// SurfaceApp is the surface of every server-side event.
const SurfaceApp = "app"

// MinIDKeyLen is the shortest key, in bytes, IDs may be hashed under.
const MinIDKeyLen = 32

// ErrConfig reports a configuration that cannot work.
var ErrConfig = errors.New("analytics: invalid configuration")

// Event is one product event.
type Event struct {
	// Name must be registered.
	Name string
	// Site is the product the event belongs to. Required.
	Site string
	// PrincipalID is the SystemAuth principal. It is hashed before sending
	// and never sent as it is. Required.
	PrincipalID string
	// OrganizationID, if set, is hashed into the org_id property.
	OrganizationID string
	// Props holds the event's registered properties. Values must be
	// strings, booleans or numbers.
	Props map[string]any
	// Time is when the event happened; zero means now.
	Time time.Time
}

// Client captures events.
type Client interface {
	// Capture queues e for sending. It never blocks and never fails; an
	// event that is invalid, or that cannot be queued or sent, is logged
	// by name and dropped.
	Capture(ctx context.Context, e Event)
	// Close stops accepting events and sends those queued, until ctx ends.
	Close(ctx context.Context) error
}

// Nop returns a client that discards every event.
func Nop() Client { return nop{} }

type nop struct{}

func (nop) Capture(context.Context, Event) {}
func (nop) Close(context.Context) error    { return nil }

// DistinctID returns the analytics ID of a principal: the hex HMAC-SHA256 of
// its ID under key. Use it to find a person's events for export or erasure.
func DistinctID(key []byte, principalID string) string {
	return keyedHash(key, "principal:", principalID)
}

// OrganizationRef returns the org_id sent for an organization, keyed like
// [DistinctID] but in its own namespace, so a principal and an organization
// with the same ID do not match.
func OrganizationRef(key []byte, organizationID string) string {
	return keyedHash(key, "organization:", organizationID)
}

func keyedHash(key []byte, namespace, id string) string {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(namespace + id)) // a hash.Hash never returns an error
	return hex.EncodeToString(m.Sum(nil))
}
