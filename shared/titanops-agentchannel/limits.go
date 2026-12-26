package agentchannel

import (
	"errors"
	"fmt"
	"sync"
	"time"
)

// Limits bound what one agent, and all agents together, can cost the core. A zero field
// takes the default. Every limit has a finite default: there is no "unlimited".
type Limits struct {
	// MaxMessageBytes is the largest gRPC message the core reads. Default 160 KiB, above the largest CloudEvents JSON.
	MaxMessageBytes int
	// MaxConnections caps open TCP connections. Default 256.
	MaxConnections int
	// MaxConnectionsPerIdentity caps the open connections of one module, counted after the
	// TLS handshake. A connection of a certificate that maps to no module counts against one
	// shared "unmapped" key. Default 8.
	MaxConnectionsPerIdentity int
	// MaxStreams caps open Ingest streams in total. Default 128.
	MaxStreams int
	// MaxStreamsPerIdentity caps open streams of one module. Default 4.
	MaxStreamsPerIdentity int

	// Event rates, in events per second with a burst, as token buckets. A stream has its own
	// bucket, each identity has one shared by its streams, and the core has one for all.
	// A zero StreamRate or StreamBurst follows the identity value (after its default).
	//
	// The sustained rates must fit the replay cache: an accepted id is kept for the event
	// window (65 minutes by default), so IdentityRate times the window must not exceed
	// ReplayMaxPerIdentity and GlobalRate times the window must not exceed ReplayMaxEntries,
	// else the cache fills and events are refused with OVERLOADED. The defaults (16/s per
	// module, 64/s in total) fit the default cache (65536 and 262144 entries). New logs a
	// warning when a configuration does not fit (see ReplayCapacityWarning).
	StreamRate, StreamBurst     float64
	IdentityRate, IdentityBurst float64
	GlobalRate, GlobalBurst     float64

	// MaxStreamLifetime closes a stream that is older than this, so a new TLS handshake
	// re-checks the certificate, the CA bundle and the mapping. Default 1h.
	MaxStreamLifetime time.Duration
	// IdleTimeout closes a stream that sent nothing for this long. Default 5m.
	IdleTimeout time.Duration
	// HandshakeTimeout bounds the TLS handshake. Default 10s.
	HandshakeTimeout time.Duration
	// MaxConsecutiveRejects closes a stream after this many rejected events in a row. Default 100.
	MaxConsecutiveRejects int

	// QueueSize is the bounded queue between the streams and the correlation engine. A full
	// queue rejects events with OVERLOADED, it never blocks a stream or the kernel. Default 1024.
	QueueSize int
	// Workers deliver queued events to the engine. Default 1.
	Workers int
	// ReplayMaxEntries bounds the memory of the duplicate-event tracker. Default 262144,
	// enough for GlobalRate 64 over a 65 minute window.
	ReplayMaxEntries int
	// ReplayMaxPerIdentity bounds the share of one module in it. Default 65536, enough for
	// IdentityRate 16 over a 65 minute window.
	ReplayMaxPerIdentity int
}

// DefaultLimits returns the defaults.
func DefaultLimits() Limits {
	return Limits{}.withDefaults()
}

func (l Limits) withDefaults() Limits {
	def := func(v *int, d int) {
		if *v == 0 {
			*v = d
		}
	}
	defF := func(v *float64, d float64) {
		if *v == 0 {
			*v = d
		}
	}
	defD := func(v *time.Duration, d time.Duration) {
		if *v == 0 {
			*v = d
		}
	}
	def(&l.MaxMessageBytes, 160<<10)
	def(&l.MaxConnections, 256)
	def(&l.MaxConnectionsPerIdentity, 8)
	def(&l.MaxStreams, 128)
	def(&l.MaxStreamsPerIdentity, 4)
	defF(&l.IdentityRate, 16)
	defF(&l.IdentityBurst, 200)
	defF(&l.StreamRate, l.IdentityRate) // after the identity default, so the identity limit binds
	defF(&l.StreamBurst, l.IdentityBurst)
	defF(&l.GlobalRate, 64)
	defF(&l.GlobalBurst, 1000)
	defD(&l.MaxStreamLifetime, time.Hour)
	defD(&l.IdleTimeout, 5*time.Minute)
	defD(&l.HandshakeTimeout, 10*time.Second)
	def(&l.MaxConsecutiveRejects, 100)
	def(&l.QueueSize, 1024)
	def(&l.Workers, 1)
	def(&l.ReplayMaxEntries, 262144)
	def(&l.ReplayMaxPerIdentity, 65536)
	return l
}

// validate checks a limits value after defaults. Negative or inconsistent values fail.
func (l Limits) validate() error {
	ints := map[string]int{
		"MaxMessageBytes": l.MaxMessageBytes, "MaxConnections": l.MaxConnections, "MaxConnectionsPerIdentity": l.MaxConnectionsPerIdentity, "MaxStreams": l.MaxStreams,
		"MaxStreamsPerIdentity": l.MaxStreamsPerIdentity, "MaxConsecutiveRejects": l.MaxConsecutiveRejects,
		"QueueSize": l.QueueSize, "Workers": l.Workers, "ReplayMaxEntries": l.ReplayMaxEntries,
		"ReplayMaxPerIdentity": l.ReplayMaxPerIdentity,
	}
	for name, v := range ints {
		if v <= 0 {
			return fmt.Errorf("limits: %s must be positive", name)
		}
	}
	floats := map[string]float64{
		"StreamRate": l.StreamRate, "StreamBurst": l.StreamBurst, "IdentityRate": l.IdentityRate,
		"IdentityBurst": l.IdentityBurst, "GlobalRate": l.GlobalRate, "GlobalBurst": l.GlobalBurst,
	}
	for name, v := range floats {
		if !(v > 0) { // also rejects NaN
			return fmt.Errorf("limits: %s must be positive", name)
		}
		if v < 1 && (name == "StreamBurst" || name == "IdentityBurst" || name == "GlobalBurst") {
			return fmt.Errorf("limits: %s must be at least 1", name)
		}
	}
	for name, d := range map[string]time.Duration{
		"MaxStreamLifetime": l.MaxStreamLifetime, "IdleTimeout": l.IdleTimeout, "HandshakeTimeout": l.HandshakeTimeout,
	} {
		if d <= 0 {
			return fmt.Errorf("limits: %s must be positive", name)
		}
	}
	if l.MaxStreamsPerIdentity > l.MaxStreams {
		return errors.New("limits: MaxStreamsPerIdentity is larger than MaxStreams")
	}
	if l.MaxConnectionsPerIdentity > l.MaxConnections {
		return errors.New("limits: MaxConnectionsPerIdentity is larger than MaxConnections")
	}
	if l.ReplayMaxPerIdentity > l.ReplayMaxEntries {
		return errors.New("limits: ReplayMaxPerIdentity is larger than ReplayMaxEntries")
	}
	return nil
}

// ReplayCapacityWarning returns a message when the sustained rates of l, over the replay
// window ttl, need more replay cache entries than l provides, or "" when they fit. Such a
// configuration works until the cache fills, then refuses events with OVERLOADED.
func (l Limits) ReplayCapacityWarning(ttl time.Duration) string {
	l = l.withDefaults()
	need := func(rate float64) float64 { return rate * ttl.Seconds() }
	switch {
	case need(l.IdentityRate) > float64(l.ReplayMaxPerIdentity):
		return fmt.Sprintf("IdentityRate %g/s over the %s replay window needs %.0f cache entries per module, ReplayMaxPerIdentity is %d: a module at that rate is refused with OVERLOADED once its share is full",
			l.IdentityRate, ttl, need(l.IdentityRate), l.ReplayMaxPerIdentity)
	case need(l.GlobalRate) > float64(l.ReplayMaxEntries):
		return fmt.Sprintf("GlobalRate %g/s over the %s replay window needs %.0f cache entries, ReplayMaxEntries is %d: events are refused with OVERLOADED once the cache is full",
			l.GlobalRate, ttl, need(l.GlobalRate), l.ReplayMaxEntries)
	}
	return ""
}

// bucket is a token bucket. It is safe for concurrent use.
type bucket struct {
	mu     sync.Mutex
	rate   float64
	burst  float64
	tokens float64
	last   time.Time
}

func newBucket(rate, burst float64, now time.Time) *bucket {
	return &bucket{rate: rate, burst: burst, tokens: burst, last: now}
}

// allow takes one token if there is one.
func (b *bucket) allow(now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if d := now.Sub(b.last); d > 0 {
		b.tokens += d.Seconds() * b.rate
		if b.tokens > b.burst {
			b.tokens = b.burst
		}
		b.last = now
	}
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// replayCache remembers the ids of accepted events per identity until they can no longer be
// accepted again (the event window has passed). Its memory is bounded: when it is full, a new
// id is refused instead of an old one forgotten, because forgetting would reopen replay.
type replayCache struct {
	mu          sync.Mutex
	ttl         time.Duration
	maxTotal    int
	maxPerIdent int
	seen        map[replayKey]time.Time
	order       []replayItem // insertion order, so expiry order, as the ttl is fixed
	head        int
	dead        int // items in order[head:] that forget left behind (an upper bound)
	perIdent    map[string]int
}

type replayKey struct{ module, id string }
type replayItem struct {
	key     replayKey
	expires time.Time
}

type replayResult int

const (
	replayNew replayResult = iota
	replayDuplicate
	replayFull
)

func newReplayCache(ttl time.Duration, maxTotal, maxPerIdent int) *replayCache {
	return &replayCache{ttl: ttl, maxTotal: maxTotal, maxPerIdent: maxPerIdent,
		seen: map[replayKey]time.Time{}, perIdent: map[string]int{}}
}

func (c *replayCache) purgeLocked(now time.Time) {
	for c.head < len(c.order) && !c.order[c.head].expires.After(now) {
		it := c.order[c.head]
		c.order[c.head] = replayItem{}
		c.head++
		if exp, ok := c.seen[it.key]; ok && exp.Equal(it.expires) {
			delete(c.seen, it.key)
			if c.perIdent[it.key.module]--; c.perIdent[it.key.module] <= 0 {
				delete(c.perIdent, it.key.module)
			}
		} else if c.dead > 0 {
			c.dead-- // a dead item left the queue
		}
	}
	// Compact once the dead prefix is large, so the slice does not grow without bound.
	if c.head > 1024 && c.head*2 > len(c.order) {
		c.order = append([]replayItem(nil), c.order[c.head:]...)
		c.head = 0
	}
}

// add records the id. It returns replayDuplicate if the same module already sent the id
// inside the window, and replayFull if the cache cannot take another entry.
func (c *replayCache) add(module, id string, now time.Time) replayResult {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.purgeLocked(now)
	k := replayKey{module, id}
	if _, dup := c.seen[k]; dup {
		return replayDuplicate
	}
	if len(c.seen) >= c.maxTotal || c.perIdent[module] >= c.maxPerIdent {
		return replayFull
	}
	exp := now.Add(c.ttl)
	c.seen[k] = exp
	c.perIdent[module]++
	c.order = append(c.order, replayItem{key: k, expires: exp})
	return replayNew
}

// forget removes an id that was recorded but then not queued, so the agent can retry it.
func (c *replayCache) forget(module, id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	k := replayKey{module, id}
	if _, ok := c.seen[k]; ok {
		delete(c.seen, k)
		if c.perIdent[module]--; c.perIdent[module] <= 0 {
			delete(c.perIdent, module)
		}
		// The item stays in order until its expiry. Under a full queue, add and forget cycle
		// at the event rate, so drop the dead items once they are the larger part, which keeps
		// order within about twice the live entries (plus the compaction floor).
		c.dead++
		if c.dead > 1024 && c.dead*2 > len(c.order)-c.head {
			c.compactLocked()
		}
	}
}

// compactLocked rebuilds order without the items that forget left behind.
func (c *replayCache) compactLocked() {
	live := make([]replayItem, 0, len(c.seen))
	for _, it := range c.order[c.head:] {
		if exp, ok := c.seen[it.key]; ok && exp.Equal(it.expires) {
			live = append(live, it)
		}
	}
	c.order, c.head, c.dead = live, 0, 0
}

func (c *replayCache) size() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.seen)
}
