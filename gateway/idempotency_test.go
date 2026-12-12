package gateway

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func idemHdr(key string, extra ...string) http.Header {
	h := http.Header{"Idempotency-Key": {key}}
	for i := 0; i+1 < len(extra); i += 2 {
		h.Set(extra[i], extra[i+1])
	}
	return h
}

const keyA = "aaaaaaaaaaaaaaaa-0001"

func TestIdempotencyKeyIsRequiredAndValidated(t *testing.T) {
	_, mux := seededGateway(t)
	rec := sendRaw(mux, "POST", "/v1/modules/earthworm/pause", "operator-alice", "", nil)
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), `"field":"Idempotency-Key"`) {
		t.Errorf("missing key: %d %s", rec.Code, rec.Body.String())
	}
	for _, bad := range []string{"", "short", strings.Repeat("a", 65), strings.Repeat("a", 15), "has space in it 123456", "semi;colon;123456789", "ünïcödé-1234567890123"} {
		rec := sendRaw(mux, "POST", "/v1/modules/earthworm/pause", "operator-alice", "", idemHdr(bad))
		if rec.Code != 400 {
			t.Errorf("key %q: %d", bad, rec.Code)
		}
	}
	two := http.Header{"Idempotency-Key": {keyA, "bbbbbbbbbbbbbbbb-0002"}}
	if rec := sendRaw(mux, "POST", "/v1/modules/earthworm/pause", "operator-alice", "", two); rec.Code != 400 {
		t.Errorf("two keys: %d", rec.Code)
	}
	for _, ok := range []string{strings.Repeat("a", 16), strings.Repeat("A_-9", 16), "0190a1b2-c3d4-7e5f-8a6b-7c8d9e0f1a2b", "123e4567-e89b-42d3-a456-426614174000"} {
		rec := sendRaw(mux, "POST", "/v1/modules/earthworm/pause", "operator-alice", "", idemHdr(ok))
		if rec.Code != 200 {
			t.Errorf("key %q: %d %s", ok, rec.Code, rec.Body.String())
		}
	}
	// An invalid key is rejected before anything runs.
	gw, mux2 := seededGateway(t)
	sendRaw(mux2, "POST", "/v1/modules/earthworm/pause", "operator-alice", "", idemHdr("short"))
	if _, paused := gw.overrides.PausedBy(context.Background(), "earthworm"); paused {
		t.Error("a request with an invalid key ran")
	}
	// GET needs no key, and a planned POST does not check it.
	if rec := send(mux, "GET", "/v1/actions", "viewer-vic", "", nil); rec.Code != 200 {
		t.Errorf("GET: %d", rec.Code)
	}
	if rec := sendRaw(mux, "POST", "/v1/actions", "operator-alice", "", nil); rec.Code != 501 {
		t.Errorf("planned POST: %d", rec.Code)
	}
}

func TestIdempotencyReplayDoesNotRunAgain(t *testing.T) {
	gw, mux := seededGateway(t)
	ctx := context.Background()
	first := sendRaw(mux, "POST", "/v1/modules/earthworm/pause", "operator-alice", "", idemHdr(keyA))
	if first.Code != 200 || first.Header().Get("Idempotent-Replayed") != "" {
		t.Fatalf("first: %d replayed=%q", first.Code, first.Header().Get("Idempotent-Replayed"))
	}
	auditLen := len(gw.audit.All(ctx))
	// Someone resumes the module in between. A replay must not pause it again.
	gw.overrides.ResumeModule(ctx, "earthworm", "someone")
	auditLen = len(gw.audit.All(ctx))
	second := sendRaw(mux, "POST", "/v1/modules/earthworm/pause", "operator-alice", "", idemHdr(keyA))
	if second.Code != 200 || second.Header().Get("Idempotent-Replayed") != "true" {
		t.Fatalf("replay: %d replayed=%q", second.Code, second.Header().Get("Idempotent-Replayed"))
	}
	if second.Body.String() != first.Body.String() {
		t.Errorf("replayed body differs:\n%s\n%s", first.Body.String(), second.Body.String())
	}
	if second.Header().Get("Content-Type") != first.Header().Get("Content-Type") {
		t.Error("replayed content type differs")
	}
	if _, paused := gw.overrides.PausedBy(ctx, "earthworm"); paused {
		t.Error("the replay ran the operation again")
	}
	if len(gw.audit.All(ctx)) != auditLen {
		t.Error("the replay wrote an audit entry")
	}
	if second.Header().Get(requestIDHeader) == first.Header().Get(requestIDHeader) {
		t.Error("a replay must carry its own request id")
	}
	// 4xx are stored too.
	bad1 := sendRaw(mux, "POST", "/v1/modules/nope/pause", "operator-alice", "", idemHdr("bbbbbbbbbbbbbbbb-0002"))
	bad2 := sendRaw(mux, "POST", "/v1/modules/nope/pause", "operator-alice", "", idemHdr("bbbbbbbbbbbbbbbb-0002"))
	if bad1.Code != 404 || bad2.Code != 404 || bad2.Header().Get("Idempotent-Replayed") != "true" {
		t.Errorf("4xx replay: %d %d %q", bad1.Code, bad2.Code, bad2.Header().Get("Idempotent-Replayed"))
	}
}

func TestIdempotencyMismatchIs409(t *testing.T) {
	_, mux := seededGateway(t)
	json := http.Header{"Content-Type": {"application/json"}, "Idempotency-Key": {keyA}}
	if rec := sendRaw(mux, "POST", "/v1/modules/earthworm/pause", "operator-alice", `{"reason":"one"}`, json); rec.Code != 200 {
		t.Fatalf("first: %d", rec.Code)
	}
	cases := []struct{ name, target, body string }{
		{"other body", "/v1/modules/earthworm/pause", `{"reason":"two"}`},
		{"no body", "/v1/modules/earthworm/pause", ``},
		{"other path value", "/v1/modules/tlapix/pause", `{"reason":"one"}`},
		{"other route", "/v1/modules/earthworm/resume", `{"reason":"one"}`},
	}
	for _, c := range cases {
		rec := sendRaw(mux, "POST", c.target, "operator-alice", c.body, json)
		if rec.Code != 409 || !strings.Contains(rec.Body.String(), CodeIdempotencyKeyReuse) {
			t.Errorf("%s: %d %s", c.name, rec.Code, rec.Body.String())
		}
	}
	// The same body replays.
	if rec := sendRaw(mux, "POST", "/v1/modules/earthworm/pause", "operator-alice", `{"reason":"one"}`, json); rec.Header().Get("Idempotent-Replayed") != "true" {
		t.Errorf("same request: %d", rec.Code)
	}
}

func TestIdempotencyKeysAreScopedPerIdentity(t *testing.T) {
	gw, mux := seededGateway(t)
	if rec := sendRaw(mux, "POST", "/v1/modules/earthworm/pause", "operator-alice", "", idemHdr(keyA)); rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	gw.overrides.ResumeModule(context.Background(), "earthworm", "x")
	rec := sendRaw(mux, "POST", "/v1/modules/earthworm/pause", "operator-bob", "", idemHdr(keyA))
	if rec.Code != 200 || rec.Header().Get("Idempotent-Replayed") != "" {
		t.Errorf("another identity must not see the stored response: %d replayed=%q", rec.Code, rec.Header().Get("Idempotent-Replayed"))
	}
	if by, _ := gw.overrides.PausedBy(context.Background(), "earthworm"); by != "operator-bob" {
		t.Errorf("paused by %q", by)
	}
}

// slowGateway wraps a state-changing handler that blocks until released.
func slowHandler(started, release chan struct{}, calls *atomic.Int32, status int) (*Gateway, http.Handler) {
	g := NewGateway()
	h := g.idempotent("/test", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 && started != nil {
			close(started)
			<-release
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	return g, withIdentity(h, "operator-alice")
}

// withIdentity runs h with an authenticated identity in the context.
func withIdentity(h http.Handler, id string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, Identity{ID: id, Role: RoleOperator})))
	})
}

func post(h http.Handler, key, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", "/test", strings.NewReader(body))
	req.Header.Set("Idempotency-Key", key)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestIdempotencyInFlightIs409WithRetryAfter(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	_, h := slowHandler(started, release, &calls, 200)
	done := make(chan *httptest.ResponseRecorder)
	go func() { done <- post(h, keyA, "") }()
	<-started
	rec := post(h, keyA, "")
	if rec.Code != 409 || !strings.Contains(rec.Body.String(), CodeStateConflict) || rec.Header().Get("Retry-After") != "1" {
		t.Errorf("in flight: %d retry-after=%q %s", rec.Code, rec.Header().Get("Retry-After"), rec.Body.String())
	}
	close(release)
	if first := <-done; first.Code != 200 {
		t.Errorf("first: %d", first.Code)
	}
	if rec := post(h, keyA, ""); rec.Header().Get("Idempotent-Replayed") != "true" {
		t.Errorf("after completion: %d", rec.Code)
	}
	if calls.Load() != 1 {
		t.Errorf("handler ran %d times", calls.Load())
	}
}

func TestIdempotencyConcurrentSameKeyRunsOnce(t *testing.T) {
	var calls atomic.Int32
	_, h := slowHandler(nil, nil, &calls, 200)
	var wg sync.WaitGroup
	var ok, replay, conflict atomic.Int32
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec := post(h, keyA, "")
			switch {
			case rec.Code == 200 && rec.Header().Get("Idempotent-Replayed") == "true":
				replay.Add(1)
			case rec.Code == 200:
				ok.Add(1)
			case rec.Code == 409:
				conflict.Add(1)
			default:
				t.Errorf("status %d", rec.Code)
			}
		}()
	}
	wg.Wait()
	if calls.Load() != 1 || ok.Load() != 1 || ok.Load()+replay.Load()+conflict.Load() != 64 {
		t.Errorf("calls=%d ok=%d replay=%d conflict=%d", calls.Load(), ok.Load(), replay.Load(), conflict.Load())
	}
}

func TestIdempotencyConcurrentDifferentKeysAllRun(t *testing.T) {
	var calls atomic.Int32
	_, h := slowHandler(nil, nil, &calls, 200)
	var wg sync.WaitGroup
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if rec := post(h, fmt.Sprintf("key-%016d", i), ""); rec.Code != 200 {
				t.Errorf("status %d", rec.Code)
			}
		}(i)
	}
	wg.Wait()
	if calls.Load() != 64 {
		t.Errorf("calls=%d", calls.Load())
	}
}

func TestIdempotency5xxIsNotStored(t *testing.T) {
	var calls atomic.Int32
	_, h := slowHandler(nil, nil, &calls, 500)
	post(h, keyA, "")
	rec := post(h, keyA, "")
	if calls.Load() != 2 || rec.Header().Get("Idempotent-Replayed") != "" {
		t.Errorf("a 5xx was stored: calls=%d", calls.Load())
	}
}

func TestIdempotencyPanicReleasesTheKey(t *testing.T) {
	g := NewGateway()
	var calls atomic.Int32
	h := withIdentity(g.idempotent("/test", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			panic("boom")
		}
		w.WriteHeader(200)
	})), "operator-alice")
	func() {
		defer func() { _ = recover() }()
		post(h, keyA, "")
	}()
	if rec := post(h, keyA, ""); rec.Code != 200 {
		t.Errorf("after a panic: %d, the key stayed in flight", rec.Code)
	}
}

func TestIdempotencyOversizeResponseIsNotStored(t *testing.T) {
	g := NewGateway()
	var calls atomic.Int32
	h := withIdentity(g.idempotent("/test", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte(strings.Repeat("x", idempotencyMaxBody+1)))
	})), "operator-alice")
	post(h, keyA, "")
	post(h, keyA, "")
	if calls.Load() != 2 {
		t.Errorf("calls=%d", calls.Load())
	}
}

func fp(s string) [sha256.Size]byte { return sha256.Sum256([]byte(s)) }

func TestIdempotencyStoreIsBounded(t *testing.T) {
	s := newIdempotencyStore(3, time.Hour)
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	for i := 0; i < 10; i++ {
		id := fmt.Sprintf("k%d", i)
		if res, _ := s.begin(id, fp(id)); res != idemStarted {
			t.Fatalf("%s: %v", id, res)
		}
		s.finish(id, 200, "application/json", "", "", []byte("{}"))
		if s.len() > 3 {
			t.Fatalf("store holds %d entries, max 3", s.len())
		}
	}
	// The oldest finished entry went first: k0 starts again, k9 replays.
	if res, _ := s.begin("k9", fp("k9")); res != idemReplay {
		t.Errorf("newest entry: %v", res)
	}
	if res, _ := s.begin("k0", fp("k0")); res != idemStarted {
		t.Errorf("evicted entry: %v", res)
	}
}

func TestIdempotencyStoreNeverEvictsInFlightAndFailsWhenFull(t *testing.T) {
	s := newIdempotencyStore(2, time.Hour)
	s.begin("a", fp("a"))
	s.begin("b", fp("b"))
	if res, _ := s.begin("c", fp("c")); res != idemFull {
		t.Errorf("full of in-flight entries: %v", res)
	}
	s.finish("a", 200, "", "", "", nil)
	if res, _ := s.begin("c", fp("c")); res != idemStarted {
		t.Errorf("after one finished: %v", res)
	}
	if res, _ := s.begin("b", fp("b")); res != idemInFlight {
		t.Errorf("b was evicted while in flight: %v", res)
	}
}

func TestIdempotencyStoreExpiresAfter24Hours(t *testing.T) {
	s := newIdempotencyStore(10, idempotencyTTL)
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	s.begin("a", fp("a"))
	s.finish("a", 200, "", "", "", nil)
	now = now.Add(idempotencyTTL - time.Second)
	if res, _ := s.begin("a", fp("a")); res != idemReplay {
		t.Errorf("before expiry: %v", res)
	}
	now = now.Add(2 * time.Second)
	if res, _ := s.begin("a", fp("a")); res != idemStarted {
		t.Errorf("after expiry: %v", res)
	}
	// Expired entries are purged when another key arrives.
	s.finish("a", 200, "", "", "", nil)
	now = now.Add(idempotencyTTL + time.Second)
	s.begin("z", fp("z"))
	if s.len() != 1 {
		t.Errorf("expired entries kept: %d", s.len())
	}
}

// With mismatch detection removed the same key would replay a different request's answer.
func TestMutation_FingerprintCheckMatters(t *testing.T) {
	s := newIdempotencyStore(10, time.Hour)
	s.begin("k", fp("one"))
	s.finish("k", 200, "", "", "", []byte("one"))
	if res, _ := s.begin("k", fp("two")); res != idemMismatch {
		t.Fatalf("a different fingerprint gave %v", res)
	}
}
