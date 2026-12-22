package gateway

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestExplanationServesAStrongETagAnd304(t *testing.T) {
	_, mux := seededGateway(t)
	rec := send(mux, "GET", "/v1/actions/act-1/explanation", "viewer-vic", "", nil)
	etag := rec.Header().Get("ETag")
	if rec.Code != 200 || !strings.HasPrefix(etag, `"`) || strings.HasPrefix(etag, "W/") || len(etag) < 20 {
		t.Fatalf("%d etag=%q", rec.Code, etag)
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("Cache-Control %q", rec.Header().Get("Cache-Control"))
	}
	for _, inm := range []string{etag, "W/" + etag, `"x", ` + etag, "*"} {
		r2 := send(mux, "GET", "/v1/actions/act-1/explanation", "viewer-vic", "", http.Header{"If-None-Match": {inm}})
		if r2.Code != 304 || r2.Body.Len() != 0 || r2.Header().Get("ETag") != etag {
			t.Errorf("If-None-Match %q: %d body=%q etag=%q", inm, r2.Code, r2.Body.String(), r2.Header().Get("ETag"))
		}
	}
	r3 := send(mux, "GET", "/v1/actions/act-1/explanation", "viewer-vic", "", http.Header{"If-None-Match": {`"other"`}})
	if r3.Code != 200 {
		t.Errorf("non-matching If-None-Match: %d", r3.Code)
	}
	// Another action has another tag.
	if other := send(mux, "GET", "/v1/actions/act-2/explanation", "viewer-vic", "", nil).Header().Get("ETag"); other == etag {
		t.Error("two actions share an ETag")
	}
	// A missing action has none.
	if nf := send(mux, "GET", "/v1/actions/nope/explanation", "viewer-vic", "", http.Header{"If-None-Match": {"*"}}); nf.Code != 404 {
		t.Errorf("unknown action with If-None-Match *: %d", nf.Code)
	}
}

func TestApproveNeedsIfMatch(t *testing.T) {
	gw, mux := seededGateway(t)
	etag := currentETag(mux, "act-1")
	state := func() string { a, _ := gw.actions.Get(context.Background(), "act-1"); return a.Outcome }

	rec := send(mux, "POST", "/v1/actions/act-1/approve", "operator-bob", "", nil)
	if rec.Code != 428 || !strings.Contains(rec.Body.String(), CodePreconditionRequired) {
		t.Errorf("missing If-Match: %d %s", rec.Code, rec.Body.String())
	}
	for _, bad := range []string{`"stale"`, "*", "W/" + etag, strings.TrimSuffix(etag, `"`), ""} {
		rec := send(mux, "POST", "/v1/actions/act-1/approve", "operator-bob", "", http.Header{"If-Match": {bad}})
		if rec.Code != 412 || !strings.Contains(rec.Body.String(), CodePreconditionFailed) {
			t.Errorf("If-Match %q: %d %s", bad, rec.Code, rec.Body.String())
		}
	}
	if state() != "pending" {
		t.Fatalf("a refused approve changed the action: %s", state())
	}
	if rec := send(mux, "POST", "/v1/actions/act-1/approve", "operator-bob", "", http.Header{"If-Match": {`"a","b"`, "c"}}); rec.Code != 400 {
		t.Errorf("two If-Match headers: %d", rec.Code)
	}
	if rec := send(mux, "POST", "/v1/actions/act-1/approve", "operator-bob", "", http.Header{"If-Match": {strings.Repeat("a", 129)}}); rec.Code != 400 {
		t.Errorf("long If-Match: %d", rec.Code)
	}

	// A list that holds the right tag among others is accepted.
	ok := send(mux, "POST", "/v1/actions/act-1/approve", "operator-bob", "", http.Header{"If-Match": {`"zzz", ` + etag}})
	if ok.Code != 200 {
		t.Fatalf("approve with a matching tag: %d %s", ok.Code, ok.Body.String())
	}
	newTag := ok.Header().Get("ETag")
	if newTag == "" || newTag == etag || newTag != currentETag(mux, "act-1") {
		t.Errorf("response ETag %q, old %q, current %q", newTag, etag, currentETag(mux, "act-1"))
	}
	// The tag the human read is stale now: approving again with it is a 412, and a
	// different operator who read the old state cannot decide on it.
	if rec := send(mux, "POST", "/v1/actions/act-1/reject", "operator-alice", "", http.Header{"If-Match": {etag}}); rec.Code != 412 {
		t.Errorf("reject on a stale tag: %d", rec.Code)
	}
}

func TestRejectAcceptsAnOptionalIfMatch(t *testing.T) {
	gw, mux := seededGateway(t)
	gw.actions.Add(context.Background(), AutonomousAction{ID: "act-3", Module: "tlapix", Outcome: "pending"})
	if rec := send(mux, "POST", "/v1/actions/act-3/reject", "operator-bob", "", http.Header{"If-Match": {`"stale"`}}); rec.Code != 412 {
		t.Errorf("stale: %d", rec.Code)
	}
	if a, _ := gw.actions.Get(context.Background(), "act-3"); a.Outcome != "pending" {
		t.Error("a 412 changed state")
	}
	if rec := send(mux, "POST", "/v1/actions/act-3/reject", "operator-bob", "", nil); rec.Code != 200 {
		t.Errorf("without If-Match: %d", rec.Code)
	}
}

// Two operators approve with the tag they both read. Exactly one wins.
func TestApproveRaceHasOneWinner(t *testing.T) {
	_, mux := seededGateway(t)
	etag := currentETag(mux, "act-1")
	var wg sync.WaitGroup
	var won, lost atomic.Int32
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec := send(mux, "POST", "/v1/actions/act-1/approve", "operator-bob", "", http.Header{"If-Match": {etag}})
			switch rec.Code {
			case 200:
				won.Add(1)
			case 412:
				lost.Add(1)
			default:
				t.Errorf("status %d", rec.Code)
			}
		}()
	}
	wg.Wait()
	if won.Load() != 1 || lost.Load() != 31 {
		t.Errorf("won=%d lost=%d", won.Load(), lost.Load())
	}
}

func TestApproveReplayKeepsETag(t *testing.T) {
	_, mux := seededGateway(t)
	h := http.Header{"If-Match": {currentETag(mux, "act-1")}, "Idempotency-Key": {keyA}}
	first := sendRaw(mux, "POST", "/v1/actions/act-1/approve", "operator-bob", "", h)
	again := sendRaw(mux, "POST", "/v1/actions/act-1/approve", "operator-bob", "", h)
	if first.Code != 200 || again.Code != 200 || again.Header().Get("Idempotent-Replayed") != "true" {
		t.Fatalf("%d %d replayed=%q", first.Code, again.Code, again.Header().Get("Idempotent-Replayed"))
	}
	if again.Header().Get("ETag") != first.Header().Get("ETag") || again.Body.String() != first.Body.String() {
		t.Error("the replay differs from the first response")
	}
	// A different If-Match with the same key is a reuse, not a replay.
	h2 := http.Header{"If-Match": {`"other"`}, "Idempotency-Key": {keyA}}
	if rec := sendRaw(mux, "POST", "/v1/actions/act-1/approve", "operator-bob", "", h2); rec.Code != 409 {
		t.Errorf("changed If-Match under one key: %d", rec.Code)
	}
}

func TestV1GoldenConditional(t *testing.T) {
	_, mux := seededGateway(t)
	golden(t, "problem-428", normalizeProblem(send(mux, "POST", "/v1/actions/act-1/approve", "operator-bob", "", nil)))
	golden(t, "problem-412", normalizeProblem(send(mux, "POST", "/v1/actions/act-1/approve", "operator-bob", "", http.Header{"If-Match": {`"stale"`}})))
	golden(t, "problem-400-idempotency-key", normalizeProblem(sendRaw(mux, "POST", "/v1/modules/earthworm/pause", "operator-alice", "", nil)))
	h := http.Header{"Idempotency-Key": {keyA}}
	sendRaw(mux, "POST", "/v1/modules/earthworm/pause", "operator-alice", "", h)
	golden(t, "problem-409-key-reuse", normalizeProblem(sendRaw(mux, "POST", "/v1/modules/earthworm/resume", "operator-alice", "", h)))
}
