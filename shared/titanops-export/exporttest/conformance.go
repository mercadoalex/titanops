// Package exporttest is the conformance suite every outbound sink must pass, including community
// adapters (see docs/adr/0001-vendor-neutral-integration.md). It checks delivery against golden
// events and the network rules: https only, no metadata or private destinations by default, no
// redirects, no proxy, bounded retries, bounded time and size, and no secret leakage.
//
// Use it from an external test package:
//
//	func TestMySinkConformance(t *testing.T) {
//	    exporttest.RunSinkConformance(t, exporttest.Spec{ ... })
//	}
package exporttest

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	events "github.com/mercadoalex/titanops/shared/titanops-events"
	export "github.com/mercadoalex/titanops/shared/titanops-export"
)

// Retries is the number of retries after the first attempt that the suite configures. Spec.New must
// honor the options it is given (all built-in sinks do).
const Retries = 2

// Spec describes the sink under test.
type Spec struct {
	// Name labels the sub-tests.
	Name string
	// New builds the sink for destination url. secret is the credential to put in its config; it
	// is "" when the sink has none. opts must be passed to the sink's constructor unchanged.
	New func(url, secret string, opts ...export.Option) export.Backend
	// Secret is a distinctive credential string. The suite asserts it never appears in errors,
	// names or request URLs. Leave empty for sinks without credentials.
	Secret string
	// AuthHeader and AuthValue, when set, are the header and exact value the sink must send.
	AuthHeader string
	AuthValue  func(secret string) string
	// WantPath, when set, is the path the sink must post to when the URL has no path.
	WantPath string
	// ContentType is the expected Content-Type prefix. Defaults to "application/json".
	ContentType string
	// CheckHeaders, when set, validates the request headers against the delivered body (for
	// example a signature). now is the time the request was received.
	CheckHeaders func(t *testing.T, h http.Header, body []byte, now time.Time)
	// CheckBody validates the format-specific shape of a delivered body. Optional. The suite
	// already checks the body is valid JSON and contains the event ID.
	CheckBody func(t *testing.T, body []byte, ev events.Event)
}

// GoldenEvents are the events every sink must deliver. They are valid domain events: they pass
// events.Check at their own time, and they are built through the legacy converter so the legacy
// payload handling is exercised too.
func GoldenEvents() map[string]events.Event {
	ts := time.Date(2026, 12, 8, 10, 30, 0, 123_000_000, time.UTC)
	legacy := map[string]export.Event{
		"minimal": {
			Namespace: "default", Timestamp: ts, Severity: "low", Module: "earthworm",
			EventType: "node_anomaly_detected", EventID: "00000000-0000-4000-8000-000000000001", Payload: []byte("{}"),
		},
		"full": {
			Namespace: "production", Timestamp: ts, Severity: "critical", Module: "ebeecontrol",
			EventType: "honeytoken_accessed", EventID: "00000000-0000-4000-8000-000000000002", Node: "worker-1",
			Pod: "agent-abc123", Payload: []byte(`{"score":0.95,"detail":"a \"quoted\" value"}`),
			Labels: map[string]string{"cluster": "prod-us-east", "team": "sre"},
		},
		"unicode_and_control_chars": {
			Namespace: "prod", Timestamp: ts, Severity: "medium", Module: "tlapix",
			EventType: "cert_expiry_warning", EventID: "00000000-0000-4000-8000-000000000003",
			Payload: []byte("línea\nnueva\t\u2603 <script>&"),
			Labels:  map[string]string{"name": "nandu"},
		},
		"empty_payload": {
			Namespace: "default", Timestamp: ts, Severity: "informational", Module: "quack",
			EventType: "scheduling_decision", EventID: "00000000-0000-4000-8000-000000000004",
		},
		"max_size_payload": {
			Namespace: "default", Timestamp: ts, Severity: "high", Module: "correlation",
			EventType: "incident", EventID: "00000000-0000-4000-8000-000000000005", Payload: []byte(strings.Repeat("x", 64*1024)),
		},
	}
	out := make(map[string]events.Event, len(legacy))
	for name, l := range legacy {
		e, err := export.FromLegacy(l, export.LegacyOptions{})
		if err != nil {
			panic("exporttest: golden event " + name + ": " + err.Error())
		}
		out[name] = e
	}
	return out
}

// server is a scriptable https endpoint.
type server struct {
	*httptest.Server
	mu      sync.Mutex
	reqs    []req
	handler func(n int, w http.ResponseWriter, r *http.Request)
}

type req struct {
	Method, Path, RawQuery, RawURL string
	Header                         http.Header
	Body                           []byte
}

func newServer(t *testing.T) *server {
	t.Helper()
	s := &server{handler: func(_ int, w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) }}
	s.Server = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.reqs = append(s.reqs, req{r.Method, r.URL.Path, r.URL.RawQuery, r.RequestURI, r.Header.Clone(), b})
		n := len(s.reqs)
		h := s.handler
		s.mu.Unlock()
		h(n, w, r)
	}))
	s.Server.Config.ErrorLog = log.New(io.Discard, "", 0)
	s.Server.StartTLS()
	t.Cleanup(s.Close)
	return s
}

func (s *server) requests() []req {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]req(nil), s.reqs...)
}

func (s *server) tlsConfig() *tls.Config {
	return s.Client().Transport.(*http.Transport).TLSClientConfig
}

// reach lets a sink talk to s: loopback allowed, certificate trusted, fast retries.
func (s *server) reach(extra ...export.Option) []export.Option {
	return append([]export.Option{
		export.WithNetworkPolicy(export.NetworkPolicy{AllowPrivateNetworks: true}),
		export.WithTLSConfig(s.tlsConfig()),
		export.WithRetry(Retries, time.Millisecond),
	}, extra...)
}

// RunSinkConformance runs every check against the sink described by spec.
func RunSinkConformance(t *testing.T, spec Spec) {
	t.Helper()
	ctx := context.Background()
	ev := GoldenEvents()["full"]

	t.Run(spec.Name+"/delivers_golden_events", func(t *testing.T) {
		for name, e := range GoldenEvents() {
			e := e
			t.Run(name, func(t *testing.T) {
				srv := newServer(t)
				b := spec.New(srv.URL, spec.Secret, srv.reach()...)
				if err := b.Send(ctx, e); err != nil {
					t.Fatalf("Send: %v", err)
				}
				rs := srv.requests()
				if len(rs) != 1 {
					t.Fatalf("want exactly 1 request, got %d", len(rs))
				}
				r := rs[0]
				if r.Method != http.MethodPost {
					t.Errorf("method = %s, want POST", r.Method)
				}
				wantCT := spec.ContentType
				if wantCT == "" {
					wantCT = "application/json"
				}
				if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, wantCT) {
					t.Errorf("Content-Type = %q, want %s", ct, wantCT)
				}
				if spec.Secret != "" && strings.Contains(string(r.Body), spec.Secret) {
					t.Errorf("the credential appears in the request body")
				}
				if spec.CheckHeaders != nil {
					spec.CheckHeaders(t, r.Header, r.Body, time.Now())
				}
				if spec.WantPath != "" && r.Path != spec.WantPath {
					t.Errorf("path = %q, want %q", r.Path, spec.WantPath)
				}
				if spec.AuthHeader != "" {
					if got, want := r.Header.Get(spec.AuthHeader), spec.AuthValue(spec.Secret); got != want {
						t.Errorf("%s header does not match the expected credential format", spec.AuthHeader)
					}
				}
				if !json.Valid(r.Body) {
					t.Fatalf("body is not valid JSON: %.200s", r.Body)
				}
				if !strings.Contains(string(r.Body), e.ID) {
					t.Errorf("body does not contain the event ID %q", e.ID)
				}
				if spec.CheckBody != nil {
					spec.CheckBody(t, r.Body, e)
				}
			})
		}
	})

	t.Run(spec.Name+"/secret_not_in_url_or_name", func(t *testing.T) {
		srv := newServer(t)
		b := spec.New(srv.URL, spec.Secret, srv.reach()...)
		if err := b.Send(ctx, ev); err != nil {
			t.Fatalf("Send: %v", err)
		}
		if spec.Secret == "" {
			return
		}
		for _, r := range srv.requests() {
			if strings.Contains(r.RawURL, spec.Secret) {
				t.Errorf("secret appears in the request URL")
			}
		}
		if strings.Contains(b.Name(), spec.Secret) {
			t.Errorf("secret appears in Name()")
		}
	})

	t.Run(spec.Name+"/client_error_not_retried_and_not_leaky", func(t *testing.T) {
		const echo = "UPSTREAM-ECHO-9f3a"
		srv := newServer(t)
		srv.handler = func(_ int, w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(400)
			_, _ = io.WriteString(w, echo+" "+spec.Secret)
		}
		b := spec.New(srv.URL, spec.Secret, srv.reach()...)
		err := b.Send(ctx, ev)
		if err == nil {
			t.Fatal("a 400 must be an error")
		}
		if n := len(srv.requests()); n != 1 {
			t.Errorf("4xx must not be retried, got %d requests", n)
		}
		assertNoLeak(t, err, spec.Secret, echo)
	})

	t.Run(spec.Name+"/server_error_retried_a_bounded_number_of_times", func(t *testing.T) {
		srv := newServer(t)
		srv.handler = func(_ int, w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) }
		b := spec.New(srv.URL, spec.Secret, srv.reach()...)
		err := b.Send(ctx, ev)
		if err == nil {
			t.Fatal("persistent 503 must be an error")
		}
		if n := len(srv.requests()); n != 1+Retries {
			t.Errorf("want %d attempts, got %d", 1+Retries, n)
		}
		assertNoLeak(t, err, spec.Secret)
	})

	t.Run(spec.Name+"/transient_failure_recovers", func(t *testing.T) {
		srv := newServer(t)
		srv.handler = func(n int, w http.ResponseWriter, _ *http.Request) {
			if n == 1 {
				w.WriteHeader(503)
				return
			}
			w.WriteHeader(200)
		}
		b := spec.New(srv.URL, spec.Secret, srv.reach()...)
		if err := b.Send(ctx, ev); err != nil {
			t.Fatalf("503 then 200 should succeed: %v", err)
		}
		if n := len(srv.requests()); n != 2 {
			t.Errorf("want 2 attempts, got %d", n)
		}
	})

	t.Run(spec.Name+"/redirect_not_followed", func(t *testing.T) {
		target := newServer(t)
		srv := newServer(t)
		srv.handler = func(_ int, w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, target.URL+"/stolen", http.StatusTemporaryRedirect)
		}
		b := spec.New(srv.URL, spec.Secret, srv.reach()...)
		if err := b.Send(ctx, ev); err == nil {
			t.Error("a redirect response must be an error")
		}
		if n := len(target.requests()); n != 0 {
			t.Errorf("redirect target received %d requests; redirects must not be followed", n)
		}
		if n := len(srv.requests()); n != 1 {
			t.Errorf("a redirect must not be retried, got %d requests", n)
		}
	})

	t.Run(spec.Name+"/timeout_is_bounded", func(t *testing.T) {
		release := make(chan struct{})
		srv := newServer(t)
		srv.handler = func(_ int, _ http.ResponseWriter, _ *http.Request) { <-release }
		t.Cleanup(func() { close(release) })
		b := spec.New(srv.URL, spec.Secret, srv.reach(export.WithTimeout(200*time.Millisecond), export.WithRetry(0, time.Millisecond))...)
		start := time.Now()
		err := b.Send(ctx, ev)
		if err == nil {
			t.Fatal("a hanging server must produce an error")
		}
		if d := time.Since(start); d > 3*time.Second {
			t.Errorf("Send took %v, want it bounded by the timeout", d)
		}
	})

	t.Run(spec.Name+"/context_cancel_respected", func(t *testing.T) {
		srv := newServer(t)
		b := spec.New(srv.URL, spec.Secret, srv.reach()...)
		c, cancel := context.WithCancel(ctx)
		cancel()
		if err := b.Send(c, ev); err == nil {
			t.Error("a cancelled context must produce an error")
		}
	})

	t.Run(spec.Name+"/rejects_plain_http_by_default", func(t *testing.T) {
		var hits atomic.Int32
		plain := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
		defer plain.Close()
		b := spec.New(plain.URL, spec.Secret, export.WithNetworkPolicy(export.NetworkPolicy{AllowPrivateNetworks: true}))
		err := b.Send(ctx, ev)
		if !errors.Is(err, export.ErrDestinationRejected) {
			t.Errorf("want ErrDestinationRejected, got %v", err)
		}
		if hits.Load() != 0 {
			t.Error("nothing may be sent over plain http by default")
		}
	})

	t.Run(spec.Name+"/rejects_loopback_and_private_by_default", func(t *testing.T) {
		srv := newServer(t)
		for _, u := range []string{srv.URL, "https://10.1.2.3/x", "https://192.168.1.10/x", "https://[::1]/x", "https://localhost/x"} {
			b := spec.New(u, spec.Secret, export.WithTLSConfig(srv.tlsConfig()), export.WithRetry(0, time.Millisecond))
			if err := b.Send(ctx, ev); !errors.Is(err, export.ErrDestinationRejected) {
				t.Errorf("%s: want ErrDestinationRejected, got %v", u, err)
			}
		}
		if n := len(srv.requests()); n != 0 {
			t.Errorf("loopback server received %d requests under the default policy", n)
		}
	})

	t.Run(spec.Name+"/always_rejects_metadata_and_link_local", func(t *testing.T) {
		permissive := export.WithNetworkPolicy(export.NetworkPolicy{AllowPrivateNetworks: true, AllowInsecureHTTP: true})
		for _, u := range []string{
			"https://169.254.169.254/latest/meta-data/",
			"http://169.254.169.254/",
			"https://[fe80::1]/x",
			"https://[::ffff:169.254.169.254]/x",
			"https://metadata.google.internal/computeMetadata/v1/",
			"https://0.0.0.0/x",
			"https://224.0.0.1/x",
		} {
			b := spec.New(u, spec.Secret, permissive, export.WithRetry(0, time.Millisecond))
			if err := b.Send(ctx, ev); !errors.Is(err, export.ErrDestinationRejected) {
				t.Errorf("%s: want ErrDestinationRejected even with a permissive policy, got %v", u, err)
			}
		}
	})

	t.Run(spec.Name+"/rejects_credentials_in_url", func(t *testing.T) {
		srv := newServer(t)
		u := strings.Replace(srv.URL, "https://", "https://admin:hunter2@", 1)
		b := spec.New(u, spec.Secret, srv.reach()...)
		err := b.Send(ctx, ev)
		if !errors.Is(err, export.ErrDestinationRejected) {
			t.Errorf("want ErrDestinationRejected, got %v", err)
		}
		assertNoLeak(t, err, "hunter2")
		if strings.Contains(b.Name(), "hunter2") {
			t.Error("URL credentials appear in Name()")
		}
		if n := len(srv.requests()); n != 0 {
			t.Errorf("a URL with credentials must not be contacted, got %d requests", n)
		}
	})

	t.Run(spec.Name+"/oversize_body_rejected_without_sending", func(t *testing.T) {
		srv := newServer(t)
		b := spec.New(srv.URL, spec.Secret, srv.reach(export.WithMaxRequestBytes(16))...)
		// 16 bytes is below any sink's smallest body (some sinks do not forward the raw payload).
		err := b.Send(ctx, GoldenEvents()["max_size_payload"])
		if !errors.Is(err, export.ErrPayloadTooLarge) {
			t.Errorf("want ErrPayloadTooLarge, got %v", err)
		}
		if n := len(srv.requests()); n != 0 {
			t.Errorf("oversize body was sent (%d requests)", n)
		}
	})

	t.Run(spec.Name+"/concurrent_sends", func(t *testing.T) {
		srv := newServer(t)
		b := spec.New(srv.URL, spec.Secret, srv.reach()...)
		const n = 20
		var wg sync.WaitGroup
		errs := make(chan error, n)
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				e := ev
				e.ID = fmt.Sprintf("00000000-0000-4000-8000-%012d", i+100)
				errs <- b.Send(ctx, e)
			}(i)
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Errorf("concurrent Send: %v", err)
			}
		}
		if got := len(srv.requests()); got != n {
			t.Errorf("want %d requests, got %d", n, got)
		}
	})
}

func assertNoLeak(t *testing.T, err error, forbidden ...string) {
	t.Helper()
	if err == nil {
		return
	}
	msg := err.Error()
	for _, f := range forbidden {
		if f != "" && strings.Contains(msg, f) {
			t.Errorf("error message leaks %q: %s", f, msg)
		}
	}
}
