package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// ---- idempotency: per-identity quota ----

func idemID(identity, key string) string { return identity + "\x00" + key }

// checkIdentityIsolation fills the store with one identity's keys and reports when another
// identity's earlier key lost its replay protection or the cycling identity broke its quota.
func checkIdentityIsolation(r reporter, s *idempotencyStore, cycles int) {
	b := idemID("identity-b", "key-b")
	if res, _ := s.begin(b, fp("b")); res != idemStarted {
		r.Errorf("b start: %v", res)
	}
	s.finish(b, 200, "application/json", "", "rid-b", []byte(`{"b":1}`))
	for i := 0; i < cycles; i++ {
		id := idemID("identity-a", fmt.Sprintf("key-a-%d", i))
		if res, _ := s.begin(id, fp(id)); res != idemStarted {
			r.Errorf("a key %d: %v", i, res)
			return
		}
		s.finish(id, 200, "application/json", "", "rid-a", []byte("{}"))
	}
	if n := s.identityLen("identity-a"); n > s.maxPerIdentity {
		r.Errorf("identity a holds %d keys, quota %d", n, s.maxPerIdentity)
	}
	if res, _ := s.begin(b, fp("b")); res != idemReplay {
		r.Errorf("identity b lost its key to identity a: %v", res)
	}
	// a's own oldest key is the one that was lost, its newest still replays.
	first := idemID("identity-a", "key-a-0")
	last := idemID("identity-a", fmt.Sprintf("key-a-%d", cycles-1))
	if res, _ := s.begin(last, fp(last)); res != idemReplay {
		r.Errorf("a's newest key: %v", res)
	}
	if res, _ := s.begin(first, fp(first)); res == idemReplay {
		r.Errorf("a's oldest key survived past its quota")
	}
}

func TestIdempotencyPerIdentityQuotaIsolatesIdentities(t *testing.T) {
	s := newIdempotencyStore(100, time.Hour)
	s.maxPerIdentity = 10
	c := &collector{}
	checkIdentityIsolation(c, s, 60)
	for _, m := range c.msgs {
		t.Error(m)
	}
	if got := s.counters().QuotaEvictions; got == 0 {
		t.Error("quota evictions are not counted")
	}
}

// With the default limits, one identity cycling past the global cap leaves another intact.
func TestIdempotencyOneIdentityCannotFlushOthersAtDefaultLimits(t *testing.T) {
	s := newIdempotencyStore(idempotencyMaxEntries, time.Hour)
	c := &collector{}
	checkIdentityIsolation(c, s, idempotencyMaxEntries+500)
	for _, m := range c.msgs {
		t.Error(m)
	}
	if s.len() > idempotencyMaxEntries {
		t.Errorf("store holds %d, cap %d", s.len(), idempotencyMaxEntries)
	}
}

func TestMutation_PerIdentityQuotaGuardBites(t *testing.T) {
	s := newIdempotencyStore(100, time.Hour)
	s.maxPerIdentity = 10
	s.skipQuota = true
	c := &collector{}
	checkIdentityIsolation(c, s, 60)
	if len(c.msgs) == 0 {
		t.Fatal("without the per-identity quota the isolation check must fail")
	}
}

// The global cap evicts from the identity with the most keys, never from a smaller one.
func TestIdempotencyGlobalCapEvictsFromLargestHolder(t *testing.T) {
	s := newIdempotencyStore(12, time.Hour)
	s.maxPerIdentity = 10
	small := idemID("small", "k")
	s.begin(small, fp("s"))
	s.finish(small, 200, "", "", "", nil)
	for i := 0; i < 30; i++ {
		id := idemID("big", fmt.Sprint(i))
		s.begin(id, fp(id))
		s.finish(id, 200, "", "", "", nil)
		if s.len() > 12 {
			t.Fatalf("store holds %d, cap 12", s.len())
		}
	}
	if res, _ := s.begin(small, fp("s")); res != idemReplay {
		t.Errorf("the small identity lost its key: %v", res)
	}
	// Another identity at the largest size is evicted from, not the newcomer's peers.
	for _, id := range []string{"c1", "c2"} {
		k := idemID(id, "k")
		if res, _ := s.begin(k, fp(k)); res != idemStarted {
			t.Fatalf("%s: %v", id, res)
		}
		s.finish(k, 200, "", "", "", nil)
	}
	if s.len() > 12 {
		t.Errorf("store holds %d", s.len())
	}
	if s.counters().CapacityEvictions == 0 {
		t.Error("capacity evictions are not counted")
	}
}

func TestIdempotencyQuotaWithAllKeysInFlightIs429(t *testing.T) {
	s := newIdempotencyStore(100, time.Hour)
	s.maxPerIdentity = 3
	for i := 0; i < 3; i++ {
		id := idemID("a", fmt.Sprint(i))
		if res, _ := s.begin(id, fp(id)); res != idemStarted {
			t.Fatal(res)
		}
	}
	if res, _ := s.begin(idemID("a", "x"), fp("x")); res != idemQuota {
		t.Errorf("at quota with all in flight: %v", res)
	}
	if res, _ := s.begin(idemID("b", "x"), fp("x")); res != idemStarted {
		t.Errorf("another identity: %v", res)
	}
	if s.counters().QuotaRejections != 1 {
		t.Errorf("rejections: %+v", s.counters())
	}

	// Over HTTP: a problem with code rate_limited and Retry-After.
	g := NewGateway()
	g.idem.maxPerIdentity = 1
	h := withIdentity(g.idempotent("/test", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {})), "operator-alice")
	g.idem.begin(idemID("operator-alice", "occupied-key-0000001"), fp("o"))
	rec := post(h, "another-key-00000001", "")
	if rec.Code != 429 || !strings.Contains(rec.Body.String(), CodeRateLimited) || rec.Header().Get("Retry-After") != "1" ||
		rec.Header().Get("Content-Type") != problemContentType {
		t.Errorf("%d %q %s", rec.Code, rec.Header().Get("Retry-After"), rec.Body.String())
	}
}

// ---- idempotency: replay request id ----

func problemRequestID(body []byte) string {
	var p Problem
	if err := json.Unmarshal(body, &p); err != nil {
		return "not a problem: " + err.Error()
	}
	return p.RequestID
}

func checkReplayRequestID(r reporter, g *Gateway) {
	mux := http.NewServeMux()
	g.RegisterRoutes(mux)
	hdr := idemHdr("replay-key-0000000001")
	first := sendRaw(mux, "POST", "/v1/modules/nope/pause", "operator-alice", "", hdr)
	again := sendRaw(mux, "POST", "/v1/modules/nope/pause", "operator-alice", "", hdr)
	if first.Code != 404 || again.Code != 404 || again.Header().Get(replayedHeader) != "true" {
		r.Errorf("%d %d replayed=%q", first.Code, again.Code, again.Header().Get(replayedHeader))
		return
	}
	firstID, replayID := first.Header().Get(requestIDHeader), again.Header().Get(requestIDHeader)
	if firstID == "" || firstID == replayID {
		r.Errorf("request ids: first %q replay %q", firstID, replayID)
	}
	if got := problemRequestID(first.Body.Bytes()); got != firstID {
		r.Errorf("first body request_id %q, header %q", got, firstID)
	}
	if got := problemRequestID(again.Body.Bytes()); got != replayID {
		r.Errorf("replayed body request_id %q, want the replay's own %q", got, replayID)
	}
	if got := again.Header().Get(originalRequestIDHeader); got != firstID {
		r.Errorf("%s %q, want %q", originalRequestIDHeader, got, firstID)
	}
	if first.Header().Get(originalRequestIDHeader) != "" {
		r.Errorf("the first response must not carry the original id header")
	}
}

func TestIdempotentReplayOfProblemUsesOwnRequestID(t *testing.T) {
	gw, _ := seededGateway(t)
	checkReplayRequestID(t, gw)
}

func TestIdempotentReplayOfSuccessBodyIsByteIdentical(t *testing.T) {
	_, mux := seededGateway(t)
	hdr := idemHdr("replay-key-0000000002")
	first := sendRaw(mux, "POST", "/v1/modules/earthworm/pause", "operator-alice", `{"reason":"x"}`, http.Header{
		"Idempotency-Key": hdr["Idempotency-Key"], "Content-Type": {"application/json"}})
	again := sendRaw(mux, "POST", "/v1/modules/earthworm/pause", "operator-alice", `{"reason":"x"}`, http.Header{
		"Idempotency-Key": hdr["Idempotency-Key"], "Content-Type": {"application/json"}})
	if first.Code != 200 || again.Header().Get(replayedHeader) != "true" {
		t.Fatalf("%d %q", first.Code, again.Header().Get(replayedHeader))
	}
	if first.Body.String() != again.Body.String() {
		t.Errorf("bodies differ:\n%s\n%s", first.Body.String(), again.Body.String())
	}
	if again.Header().Get(originalRequestIDHeader) != first.Header().Get(requestIDHeader) {
		t.Errorf("original id %q", again.Header().Get(originalRequestIDHeader))
	}
}

func TestMutation_ReplayRequestIDRewriteGuardBites(t *testing.T) {
	gw, _ := seededGateway(t)
	gw.idem.skipRequestIDRewrite = true
	c := &collector{}
	checkReplayRequestID(c, gw)
	if len(c.msgs) == 0 {
		t.Fatal("without the request_id rewrite the replay check must fail")
	}
}

// ---- audit: bounded ring ----

func auditEntry(i int) AutonomousAction {
	return AutonomousAction{ID: fmt.Sprint(i), Module: "earthworm", ActionType: fmt.Sprintf("act-%d", i), Outcome: "success",
		Timestamp: time.Date(2030, 1, 1, 0, 0, i%60, 0, time.UTC)}
}

func countOutcome(entries []AuditEntry, outcome string) int {
	n := 0
	for _, e := range entries {
		if e.Outcome == outcome {
			n++
		}
	}
	return n
}

func checkAuditBound(r reporter, s *AuditStore, extra int) {
	ctx := context.Background()
	total := s.Capacity() + extra
	for i := 0; i < total; i++ {
		s.RecordAction(ctx, auditEntry(i))
	}
	all := s.All(ctx)
	if len(all) > s.Capacity() {
		r.Errorf("store holds %d entries, cap %d", len(all), s.Capacity())
	}
	if want := uint64(total - (s.Capacity() - 1)); s.Evicted() != want {
		r.Errorf("evicted %d, want %d", s.Evicted(), want)
	}
	if len(all) == 0 || all[0].ActionType != AuditEvictedAction || all[0].Outcome != AuditEvictedOutcome {
		r.Errorf("no eviction marker first: %+v", all)
		return
	}
	if countOutcome(all, AuditEvictedOutcome) != 1 {
		r.Errorf("want exactly one marker")
	}
	if !strings.Contains(all[0].Reasoning, fmt.Sprint(s.Evicted())) {
		r.Errorf("marker does not state the count: %q", all[0].Reasoning)
	}
	// The newest entry is kept, the oldest was evicted.
	if last := all[len(all)-1]; last.ActionType != fmt.Sprintf("act-%d", total-1) {
		r.Errorf("newest entry lost: %q", last.ActionType)
	}
}

func TestAuditStoreIsBoundedAndEvictionIsVisible(t *testing.T) {
	c := &collector{}
	checkAuditBound(c, NewAuditStore(WithAuditCapacity(40)), 25)
	for _, m := range c.msgs {
		t.Error(m)
	}
	if got := NewAuditStore().Capacity(); got != DefaultAuditCapacity {
		t.Errorf("default capacity %d", got)
	}
	if got := NewAuditStore(WithAuditCapacity(1)).Capacity(); got != minAuditCapacity {
		t.Errorf("minimum capacity %d", got)
	}
}

func TestMutation_AuditCapGuardBites(t *testing.T) {
	s := NewAuditStore(WithAuditCapacity(40))
	s.skipCap = true
	c := &collector{}
	checkAuditBound(c, s, 25)
	if len(c.msgs) == 0 {
		t.Fatal("without the cap the bound check must fail")
	}
}

func TestAuditMarkerIsOneEntryAndAbsentBeforeEviction(t *testing.T) {
	s := NewAuditStore(WithAuditCapacity(10))
	ctx := context.Background()
	s.RecordAction(ctx, auditEntry(1))
	if len(s.All(ctx)) != 1 || s.Evicted() != 0 {
		t.Fatal("no marker before any eviction")
	}
	for i := 0; i < 50; i++ {
		s.RecordAction(ctx, auditEntry(i))
	}
	if n := len(s.Query(ctx, AuditFilter{ActionType: AuditEvictedAction})); n != 1 {
		t.Errorf("markers: %d", n)
	}
}

// checkDeniedFlood records approvals, then a denied flood far beyond capacity.
func checkDeniedFlood(r reporter, s *AuditStore) {
	ctx := context.Background()
	const approvals = 10
	for i := 0; i < approvals; i++ {
		s.RecordOverride(ctx, OverrideRequest{ModuleID: "earthworm", Operation: fmt.Sprintf("approve-%d", i), OperatorID: "alice"}, "success")
	}
	for i := 0; i < s.Capacity()*5; i++ {
		s.RecordDenied(ctx, "viewer-vic", ScopeAuditRead, "pauseModule", "earthworm", "rid")
	}
	all := s.All(ctx)
	if got := countOutcome(all, "success"); got != approvals {
		r.Errorf("approve entries kept: %d, want %d", got, approvals)
	}
	if got := countOutcome(all, OutcomeDenied); got == 0 || got > s.deniedCap() {
		r.Errorf("denied entries kept: %d, sub-cap %d", got, s.deniedCap())
	}
	if len(all) > s.Capacity() {
		r.Errorf("store holds %d, cap %d", len(all), s.Capacity())
	}
	if s.Evicted() == 0 {
		r.Errorf("the flood evicted nothing")
	}
}

func TestAuditDeniedFloodDoesNotEvictApprovals(t *testing.T) {
	c := &collector{}
	checkDeniedFlood(c, NewAuditStore(WithAuditCapacity(40)))
	for _, m := range c.msgs {
		t.Error(m)
	}
}

func TestMutation_DeniedFirstEvictionGuardBites(t *testing.T) {
	s := NewAuditStore(WithAuditCapacity(40))
	s.skipDeniedFirst = true
	c := &collector{}
	checkDeniedFlood(c, s)
	if len(c.msgs) == 0 {
		t.Fatal("without denied-first eviction the flood check must fail")
	}
}

// With nothing but approvals the oldest approvals go, and that is counted.
func TestAuditEvictsOldestOtherEntriesWhenNoDeniedLeft(t *testing.T) {
	s := NewAuditStore(WithAuditCapacity(10))
	ctx := context.Background()
	for i := 0; i < 20; i++ {
		s.RecordOverride(ctx, OverrideRequest{ModuleID: "earthworm", Operation: fmt.Sprintf("op-%d", i)}, "success")
	}
	all := s.All(ctx)
	if len(all) != 10 || s.Evicted() != 11 || all[1].ActionType != "op-11" {
		t.Errorf("len %d evicted %d second %q", len(all), s.Evicted(), all[1].ActionType)
	}
}

func TestAuditConcurrentAppendsStayBounded(t *testing.T) {
	s := NewAuditStore(WithAuditCapacity(64))
	ctx := context.Background()
	var wg sync.WaitGroup
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 500; i++ {
				switch i % 3 {
				case 0:
					s.RecordDenied(ctx, "id", ScopeAuditRead, "op", "m", "r")
				case 1:
					s.RecordAction(ctx, auditEntry(i))
				default:
					_ = s.Query(ctx, AuditFilter{})
				}
			}
		}()
	}
	wg.Wait()
	if n := len(s.All(ctx)); n > 64 {
		t.Errorf("store holds %d, cap 64", n)
	}
	if s.Evicted() == 0 {
		t.Error("no evictions counted")
	}
}

func TestV1AuditEntriesExposeEvictedTotal(t *testing.T) {
	gw, mux := seededGateway(t)
	if got := send(mux, "GET", "/v1/audit-entries", "viewer-vic", "", nil).Header().Get(auditEvictedHeader); got != "0" {
		t.Errorf("%s = %q, want 0", auditEvictedHeader, got)
	}
	gw.audit = NewAuditStore(WithAuditCapacity(8))
	for i := 0; i < 20; i++ {
		gw.audit.RecordAction(context.Background(), auditEntry(i))
	}
	rec := send(mux, "GET", "/v1/audit-entries?page_size=200", "viewer-vic", "", nil)
	if got := rec.Header().Get(auditEvictedHeader); got != "13" {
		t.Errorf("%s = %q, want 13", auditEvictedHeader, got)
	}
	if !strings.Contains(rec.Body.String(), AuditEvictedAction) {
		t.Errorf("marker missing from the page: %s", rec.Body.String())
	}
}
