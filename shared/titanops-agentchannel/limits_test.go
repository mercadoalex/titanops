package agentchannel

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	events "github.com/mercadoalex/titanops/shared/titanops-events"
)

var t0 = time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

func TestBucket(t *testing.T) {
	b := newBucket(10, 3, t0)
	for i := 0; i < 3; i++ {
		if !b.allow(t0) {
			t.Fatalf("burst token %d refused", i)
		}
	}
	if b.allow(t0) {
		t.Fatal("a fourth token inside the burst was allowed")
	}
	if b.allow(t0.Add(50 * time.Millisecond)) { // 0.5 token
		t.Fatal("half a token was enough")
	}
	if !b.allow(t0.Add(100 * time.Millisecond)) {
		t.Fatal("a token did not refill after 1/rate")
	}
	// A long pause refills to the burst only.
	n := 0
	for b.allow(t0.Add(time.Hour)) {
		n++
	}
	if n != 3 {
		t.Fatalf("refilled to %d, want the burst of 3", n)
	}
	// A clock that goes back does not grant tokens.
	if b.allow(t0) {
		t.Fatal("tokens from a clock that went backwards")
	}
}

func TestReplayCache(t *testing.T) {
	c := newReplayCache(time.Minute, 4, 3)
	if c.add("a", "1", t0) != replayNew || c.add("a", "1", t0) != replayDuplicate {
		t.Fatal("duplicate not detected")
	}
	if c.add("b", "1", t0) != replayNew {
		t.Fatal("the same id from another module must be new")
	}
	// Per-identity cap.
	c.add("a", "2", t0)
	c.add("a", "3", t0)
	if c.add("a", "4", t0) != replayFull {
		t.Fatal("per-identity cap not enforced")
	}
	// Total cap: 4 entries (a:1,2,3 and b:1). A fifth refuses, an old entry is not forgotten.
	if c.add("c", "1", t0) != replayFull {
		t.Fatal("total cap not enforced")
	}
	if c.add("a", "1", t0.Add(59*time.Second)) != replayDuplicate {
		t.Fatal("an entry was forgotten before its time")
	}
	// After the ttl the entries are gone and the room is back.
	if c.add("a", "1", t0.Add(time.Minute)) != replayNew {
		t.Fatal("an entry outlived its ttl")
	}
	if c.size() > 4 {
		t.Fatalf("size %d over the bound", c.size())
	}
	// forget makes a retry possible and does not shorten a later entry.
	d := newReplayCache(time.Minute, 10, 10)
	d.add("a", "x", t0)
	d.forget("a", "x")
	if d.add("a", "x", t0.Add(30*time.Second)) != replayNew {
		t.Fatal("forgotten id refused")
	}
	if d.add("a", "x", t0.Add(70*time.Second)) != replayDuplicate {
		t.Fatal("a stale expiry removed the newer entry")
	}
}

func TestReplayCacheMemoryStaysBounded(t *testing.T) {
	c := newReplayCache(time.Second, 1000, 1000)
	now := t0
	for i := 0; i < 50000; i++ {
		now = now.Add(10 * time.Millisecond)
		c.add("m", strconv.Itoa(i), now)
		if c.size() > 1000 {
			t.Fatalf("size %d", c.size())
		}
	}
	if len(c.order)-c.head > 1000 || len(c.order) > 5000 {
		t.Fatalf("order slice grew to %d (head %d)", len(c.order), c.head)
	}
}

func TestLimitsDefaultsAndValidation(t *testing.T) {
	if err := DefaultLimits().validate(); err != nil {
		t.Fatal(err)
	}
	for name, l := range map[string]Limits{
		"negative queue":       {QueueSize: -1},
		"negative rate":        {IdentityRate: -1},
		"burst under one":      {GlobalBurst: 0.5},
		"negative timeout":     {IdleTimeout: -time.Second},
		"per identity > total": {MaxStreams: 2, MaxStreamsPerIdentity: 3},
		"replay share > total": {ReplayMaxEntries: 10, ReplayMaxPerIdentity: 20},
	} {
		if err := l.withDefaults().validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// New fails closed: no start without a policy, TLS files, CA bundle or sink.
func TestNewFailsClosed(t *testing.T) {
	ca := newCA(t, "ca")
	dir := t.TempDir()
	sc := ca.serverCert(t)
	files := TLSFiles{CertFile: filepath.Join(dir, "c"), KeyFile: filepath.Join(dir, "k"), ClientCAFile: filepath.Join(dir, "ca")}
	for p, b := range map[string][]byte{files.CertFile: sc.certPEM, files.KeyFile: sc.keyPEM, files.ClientCAFile: ca.pem} {
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	policy := IdentityPolicy{TrustDomain: "td.local", Modules: map[ServiceAccount]string{{Namespace: "ns", Name: "a"}: "earthworm"}}
	good := Config{Policy: policy, TLS: files, ReloadInterval: -1}
	srv, err := New(good, &recSink{})
	if err != nil {
		t.Fatal(err)
	}
	_ = srv.Shutdown(context.Background())

	mut := map[string]func(*Config){
		"no policy":         func(c *Config) { c.Policy = IdentityPolicy{} },
		"no mapping":        func(c *Config) { c.Policy.Modules = nil },
		"no cert file":      func(c *Config) { c.TLS.CertFile = "" },
		"no key file":       func(c *Config) { c.TLS.KeyFile = "" },
		"no CA file":        func(c *Config) { c.TLS.ClientCAFile = "" },
		"missing cert file": func(c *Config) { c.TLS.CertFile = filepath.Join(dir, "nope") },
		"missing CA file":   func(c *Config) { c.TLS.ClientCAFile = filepath.Join(dir, "nope") },
		"CA file is a key":  func(c *Config) { c.TLS.ClientCAFile = files.KeyFile },
		"key of another cert": func(c *Config) {
			other := ca.serverCert(t)
			p := filepath.Join(dir, "other.key")
			_ = os.WriteFile(p, other.keyPEM, 0o600)
			c.TLS.KeyFile = p
		},
		"bad limits": func(c *Config) { c.Limits.QueueSize = -5 },
	}
	for name, m := range mut {
		cfg := good
		cfg.Policy.Modules = map[ServiceAccount]string{{Namespace: "ns", Name: "a"}: "earthworm"}
		m(&cfg)
		if s, err := New(cfg, &recSink{}); err == nil {
			_ = s.Shutdown(context.Background())
			t.Errorf("%s: New succeeded", name)
		} else if strings.HasPrefix(name, "no ") && strings.HasSuffix(name, " file") && !strings.Contains(err.Error(), "plain gRPC is not allowed") {
			t.Errorf("%s: the error does not say why: %v", name, err)
		} else if strings.Contains(err.Error(), "PRIVATE KEY") {
			t.Errorf("%s: the error carries key material", name)
		}
	}
	if _, err := New(good, nil); err == nil {
		t.Error("New without a sink succeeded")
	}
}

func TestClassifyAndHandshakeClass(t *testing.T) {
	if got := handshakeClass(errString("tls: client didn't provide a certificate")); got != "no_client_certificate" {
		t.Error(got)
	}
	if got := handshakeClass(errString("something we have not seen")); got != "other" {
		t.Error(got)
	}
	_ = events.CodeTimeSkew
}

type errString string

func (e errString) Error() string { return string(e) }

// The defaults must let a module send at its sustained rate for longer than the replay window
// without the cache refusing events (review: 100/s over a 65 minute window needs 390000
// entries per module, the cache held 65536).
func TestDefaultRatesFitTheReplayCache(t *testing.T) {
	l := DefaultLimits()
	ttl := events.DefaultMaxAge + events.DefaultMaxFutureSkew
	if w := l.ReplayCapacityWarning(ttl); w != "" {
		t.Fatalf("defaults do not fit: %s", w)
	}
	c := newReplayCache(ttl, l.ReplayMaxEntries, l.ReplayMaxPerIdentity)
	now, n := t0, 0
	step := time.Duration(float64(time.Second) / l.IdentityRate)
	for now.Sub(t0) < 2*ttl { // two windows, so the steady state is reached
		now = now.Add(step)
		n++
		if c.add("m", strconv.Itoa(n), now) != replayNew {
			t.Fatalf("event %d (%s in) refused at the default sustained rate", n, now.Sub(t0))
		}
	}
	// All modules together at the global rate.
	g := newReplayCache(ttl, l.ReplayMaxEntries, l.ReplayMaxPerIdentity)
	now, n = t0, 0
	step = time.Duration(float64(time.Second) / l.GlobalRate)
	for now.Sub(t0) < 2*ttl {
		now = now.Add(step)
		n++
		if g.add("m"+strconv.Itoa(n%8), strconv.Itoa(n), now) != replayNew {
			t.Fatalf("event %d (%s in) refused at the default global rate", n, now.Sub(t0))
		}
	}
	// A configuration that does not fit is reported.
	if w := (Limits{IdentityRate: 100}).ReplayCapacityWarning(ttl); !strings.Contains(w, "IdentityRate") {
		t.Fatalf("no warning for 100/s per module: %q", w)
	}
	if w := (Limits{GlobalRate: 500}).ReplayCapacityWarning(ttl); !strings.Contains(w, "GlobalRate") {
		t.Fatalf("no warning for 500/s in total: %q", w)
	}
}

// With no stream rate configured the stream bucket follows the identity bucket (review: it got
// 50/100 against an identity budget of 100/200 when the environment was unset).
func TestStreamLimitsFollowTheIdentityLimits(t *testing.T) {
	d := DefaultLimits()
	if d.StreamRate != d.IdentityRate || d.StreamBurst != d.IdentityBurst {
		t.Fatalf("defaults: stream %g/%g identity %g/%g", d.StreamRate, d.StreamBurst, d.IdentityRate, d.IdentityBurst)
	}
	l := Limits{IdentityRate: 7, IdentityBurst: 9}.withDefaults()
	if l.StreamRate != 7 || l.StreamBurst != 9 {
		t.Fatalf("stream %g/%g, want 7/9", l.StreamRate, l.StreamBurst)
	}
	l = Limits{IdentityRate: 7, StreamRate: 3}.withDefaults()
	if l.StreamRate != 3 {
		t.Fatalf("an explicit stream rate was replaced: %g", l.StreamRate)
	}
}

// forget leaves the item in order, so add and forget cycling at the event rate (a full queue)
// must not grow the slice up to rate times the window.
func TestReplayCacheOrderStaysBoundedWhenIdsAreForgotten(t *testing.T) {
	c := newReplayCache(time.Hour, 1000, 1000)
	now := t0
	for i := 0; i < 100000; i++ {
		now = now.Add(time.Millisecond)
		id := strconv.Itoa(i)
		if c.add("m", id, now) != replayNew {
			t.Fatal("refused")
		}
		c.forget("m", id)
	}
	if n := len(c.order) - c.head; n > 5000 {
		t.Fatalf("order holds %d dead items", n)
	}
	// Live entries survive the compaction.
	for i := 0; i < 50; i++ {
		c.add("m", "live"+strconv.Itoa(i), now)
	}
	for i := 0; i < 5000; i++ {
		id := "x" + strconv.Itoa(i)
		c.add("m", id, now)
		c.forget("m", id)
	}
	for i := 0; i < 50; i++ {
		if c.add("m", "live"+strconv.Itoa(i), now) != replayDuplicate {
			t.Fatalf("live id %d lost by the compaction", i)
		}
	}
}

func TestConnectionLimitValidation(t *testing.T) {
	if err := (Limits{MaxConnections: 2, MaxConnectionsPerIdentity: 3}).withDefaults().validate(); err == nil {
		t.Fatal("per identity connections above the total accepted")
	}
	if DefaultLimits().MaxConnectionsPerIdentity != 8 {
		t.Fatal("default per identity connections")
	}
}
