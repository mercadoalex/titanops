package agentchannel

import (
	"sync"
	"sync/atomic"

	agentv1 "github.com/mercadoalex/titanops/shared/titanops-agentchannel/gen/titanops/agent/v1"
)

// Stats is a snapshot of the channel counters. Nothing in it names an identity value from a
// certificate or an event: only the module names the core configured.
type Stats struct {
	StreamsOpen        int64
	StreamsTotal       uint64
	StreamsRefused     uint64 // refused for the stream caps
	HandshakeFailures  uint64 // TLS handshake failed: no or bad client certificate, TLS < 1.3, not TLS
	ConnectionsRefused uint64 // refused after the handshake for the per-identity connection cap
	IdentityRejected   uint64 // certificate verified but not an allowed identity
	EventsAccepted     uint64
	EventsRejected     map[string]uint64 // by reason, for example "RATE_LIMITED"
	AcceptedByModule   map[string]uint64
	OversizeMessages   uint64
	StreamsClosedLimit uint64 // closed for lifetime, idle, certificate expiry or too many rejects
	DeliveredToEngine  uint64
	SinkErrors         uint64
	QueueDepth         int
	ReplayEntries      int
	TLSReloads         uint64
	TLSReloadErrors    uint64
	ServerCertNotAfter int64 // unix seconds
}

type counters struct {
	streamsOpen, streamsTotal, streamsRefused atomic.Int64
	handshakeFailures, identityRejected       atomic.Uint64
	connsRefused                              atomic.Uint64
	accepted, oversize, closedLimit           atomic.Uint64
	delivered, sinkErrors                     atomic.Uint64
	reloads, reloadErrors                     atomic.Uint64
	rejected                                  [16]atomic.Uint64 // indexed by RejectReason
	byModule                                  syncCounterMap
}

func reasonName(r agentv1.RejectReason) string { return r.String()[len("REJECT_REASON_"):] }

// syncCounterMap counts by a key. The keys are module names from the configured mapping, so
// the map is bounded by the configuration.
type syncCounterMap struct{ m sync.Map }

func (c *syncCounterMap) inc(key string) {
	v, _ := c.m.LoadOrStore(key, new(atomic.Uint64))
	v.(*atomic.Uint64).Add(1)
}

func (c *syncCounterMap) snapshot() map[string]uint64 {
	out := map[string]uint64{}
	c.m.Range(func(k, v any) bool {
		out[k.(string)] = v.(*atomic.Uint64).Load()
		return true
	})
	return out
}
