package gateway

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"pgregory.net/rapid"
)

// Tests of the action state machine (only "pending" can be decided), the decide lock that
// the v1 and legacy routes share, and the cursor key entropy check. Tests whose name ends in
// "Mutation" disable one guard on purpose and expect the behavior the guard protects to break.

func legacyDecision(mux http.Handler, as, op, id string) *httptest.ResponseRecorder {
	body := fmt.Sprintf(`{"operation":%q,"action_id":%q}`, op, id)
	return sendRaw(mux, "POST", "/api/overrides", as, body, http.Header{"Content-Type": {"application/json"}})
}

func overrideEntries(gw *Gateway, op string) []AuditEntry {
	var out []AuditEntry
	for _, e := range gw.audit.All(context.Background()) {
		if e.ActionType == op {
			out = append(out, e)
		}
	}
	return out
}

func outcomeOf(gw *Gateway, id string) string {
	a, _ := gw.actions.Get(context.Background(), id)
	return a.Outcome
}

var terminalOutcomes = []string{"success", "failed", "rejected", "paused", "weird-unknown", ""}

func TestTransitionStoreStateMachine(t *testing.T) {
	ctx := context.Background()
	s := NewActionStore()
	s.Add(ctx, AutonomousAction{ID: "a", Outcome: "pending"})
	if _, err := s.Transition(ctx, "nope", "pending", "success", "op"); !errors.Is(err, ErrActionNotFound) {
		t.Errorf("unknown id: %v", err)
	}
	if prev, err := s.Transition(ctx, "a", "pending", "success", "bob"); err != nil || prev.Outcome != "pending" {
		t.Fatalf("pending to success: %v %+v", err, prev)
	}
	// Same-state repeat and any other transition from a terminal state are refused.
	for _, to := range []string{"success", "rejected"} {
		if _, err := s.Transition(ctx, "a", "pending", to, "eve"); !errors.Is(err, ErrActionNotPending) {
			t.Errorf("repeat to %s: %v", to, err)
		}
	}
	if a, _ := s.Get(ctx, "a"); a.Outcome != "success" || a.OverrideBy != "bob" {
		t.Errorf("a refused transition changed the action: %+v", a)
	}
	for _, from := range terminalOutcomes {
		s.Add(ctx, AutonomousAction{ID: "t-" + from, Outcome: from})
		for _, to := range []string{"success", "rejected"} {
			if from == "pending" {
				continue
			}
			if _, err := s.Transition(ctx, "t-"+from, "pending", to, "eve"); !errors.Is(err, ErrActionNotPending) {
				t.Errorf("%q to %s: %v", from, to, err)
			}
		}
		if got, _ := s.Get(ctx, "t-"+from); got.Outcome != from || got.OverrideBy != "" {
			t.Errorf("terminal %q changed: %+v", from, got)
		}
	}
	if err := errors.Unwrap(ErrActionNotPending); err != nil || strings.Contains(ErrActionNotPending.Error(), "t-") {
		t.Error("sentinel must be plain")
	}
}

func TestDecisionOnNonPendingActionIs409OnBothRoutes(t *testing.T) {
	for _, from := range terminalOutcomes {
		for _, op := range []string{"approve", "reject"} {
			gw, mux := legacySeededGateway(t)
			gw.actions.setOutcomeForTest("act-1", from)
			before, _ := gw.actions.Get(context.Background(), "act-1")
			auditBefore := len(gw.audit.All(context.Background()))

			h := http.Header{}
			if op == "approve" {
				h.Set("If-Match", currentETag(mux, "act-1"))
			}
			rec := send(mux, "POST", "/v1/actions/act-1/"+op, "operator-bob", "", h)
			if rec.Code != 409 || !strings.Contains(rec.Body.String(), CodeStateConflict) {
				t.Errorf("v1 %s from %q: %d %s", op, from, rec.Code, rec.Body.String())
			}
			leg := legacyDecision(mux, "operator-bob", op, "act-1")
			if leg.Code != 409 {
				t.Errorf("legacy %s from %q: %d", op, from, leg.Code)
			}
			after, _ := gw.actions.Get(context.Background(), "act-1")
			if after.Outcome != before.Outcome || after.OverrideBy != before.OverrideBy {
				t.Errorf("%s from %q changed the action: %+v", op, from, after)
			}
			if len(gw.audit.All(context.Background())) != auditBefore {
				t.Errorf("%s from %q wrote an audit entry", op, from)
			}
		}
	}
}

func TestPendingTransitions(t *testing.T) {
	for _, tc := range []struct{ op, want string }{{"approve", "success"}, {"reject", "rejected"}} {
		for _, route := range []string{"v1", "legacy"} {
			gw, mux := legacySeededGateway(t)
			var code int
			if route == "v1" {
				h := http.Header{}
				if tc.op == "approve" {
					h.Set("If-Match", currentETag(mux, "act-1"))
				}
				code = send(mux, "POST", "/v1/actions/act-1/"+tc.op, "operator-bob", "", h).Code
			} else {
				code = legacyDecision(mux, "operator-bob", tc.op, "act-1").Code
			}
			if code != 200 || outcomeOf(gw, "act-1") != tc.want {
				t.Errorf("%s %s: %d outcome %q", route, tc.op, code, outcomeOf(gw, "act-1"))
			}
			// The same decision again, and the opposite one, are refused.
			for _, op2 := range []string{"approve", "reject"} {
				if c := legacyDecision(mux, "operator-bob", op2, "act-1").Code; c != 409 {
					t.Errorf("%s %s then legacy %s: %d", route, tc.op, op2, c)
				}
			}
		}
	}
}

func TestRejectWithoutIfMatchCannotOverwriteApproved(t *testing.T) {
	gw, mux := legacySeededGateway(t)
	if rec := send(mux, "POST", "/v1/actions/act-1/approve", "operator-bob", "", http.Header{"If-Match": {currentETag(mux, "act-1")}}); rec.Code != 200 {
		t.Fatalf("approve: %d", rec.Code)
	}
	if rec := send(mux, "POST", "/v1/actions/act-1/reject", "operator-alice", "", nil); rec.Code != 409 {
		t.Errorf("reject after approve: %d", rec.Code)
	}
	if a, _ := gw.actions.Get(context.Background(), "act-1"); a.Outcome != "success" || a.OverrideBy != "operator-bob" {
		t.Errorf("approved action was overwritten: %+v", a)
	}
}

func TestLegacyDashboardFlowStillWorksAndIsMarked(t *testing.T) {
	gw, mux := legacySeededGateway(t)
	rec := legacyDecision(mux, "operator-bob", "approve", "act-1")
	if rec.Code != 200 {
		t.Fatalf("legacy approve without If-Match: %d", rec.Code)
	}
	es := overrideEntries(gw, "approve")
	if len(es) != 1 || es[0].Reasoning != LegacyOverrideReasoning || es[0].OperatorID != "operator-bob" {
		t.Errorf("audit: %+v", es)
	}
	// The v1 path keeps the plain reasoning.
	gw2, mux2 := legacySeededGateway(t)
	send(mux2, "POST", "/v1/actions/act-1/approve", "operator-bob", "", http.Header{"If-Match": {currentETag(mux2, "act-1")}})
	if es := overrideEntries(gw2, "approve"); len(es) != 1 || es[0].Reasoning != "operator override" {
		t.Errorf("v1 audit: %+v", es)
	}
}

// raceGateway returns a gateway with n pending actions p-0..p-(n-1).
func raceGateway(t *testing.T, n int) (*Gateway, http.Handler) {
	gw, mux := legacySeededGateway(t)
	for i := 0; i < n; i++ {
		gw.actions.Add(context.Background(), AutonomousAction{ID: fmt.Sprintf("p-%d", i), Module: "earthworm", Outcome: "pending"})
	}
	return gw, mux
}

func TestConcurrentApproveRejectExactlyOneWinner(t *testing.T) {
	gw, mux := raceGateway(t, 1)
	etag := currentETag(mux, "p-0")
	var wg sync.WaitGroup
	var approveWins, rejectWins, conflicts atomic.Int32
	start := make(chan struct{})
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			var code int
			approve := i%2 == 0
			switch i % 4 {
			case 0:
				code = send(mux, "POST", "/v1/actions/p-0/approve", "operator-bob", "", http.Header{"If-Match": {etag}}).Code
			case 1:
				code = send(mux, "POST", "/v1/actions/p-0/reject", "operator-bob", "", nil).Code
			case 2:
				code = legacyDecision(mux, "operator-alice", "approve", "p-0").Code
			case 3:
				code = legacyDecision(mux, "operator-alice", "reject", "p-0").Code
			}
			switch code {
			case 200:
				if approve {
					approveWins.Add(1)
				} else {
					rejectWins.Add(1)
				}
			case 409, 412:
				conflicts.Add(1)
			default:
				t.Errorf("status %d", code)
			}
		}(i)
	}
	close(start)
	wg.Wait()
	if approveWins.Load()+rejectWins.Load() != 1 || conflicts.Load() != 39 {
		t.Fatalf("approve wins %d, reject wins %d, conflicts %d", approveWins.Load(), rejectWins.Load(), conflicts.Load())
	}
	want := "rejected"
	if approveWins.Load() == 1 {
		want = "success"
	}
	if got := outcomeOf(gw, "p-0"); got != want {
		t.Errorf("final outcome %q, winner implies %q", got, want)
	}
	if n := len(overrideEntries(gw, "approve")) + len(overrideEntries(gw, "reject")); n != 1 {
		t.Errorf("%d override audit entries, want 1", n)
	}
}

func TestConcurrentDecisionsOnManyActions(t *testing.T) {
	const n = 50
	gw, mux := raceGateway(t, n)
	var wg sync.WaitGroup
	var ok atomic.Int32
	for i := 0; i < n; i++ {
		for _, op := range []string{"approve", "reject"} {
			wg.Add(1)
			go func(i int, op string) {
				defer wg.Done()
				if legacyDecision(mux, "operator-bob", op, fmt.Sprintf("p-%d", i)).Code == 200 {
					ok.Add(1)
				}
			}(i, op)
		}
	}
	wg.Wait()
	if ok.Load() != n {
		t.Errorf("%d decisions won, want %d", ok.Load(), n)
	}
	if got := len(overrideEntries(gw, "approve")) + len(overrideEntries(gw, "reject")); got != n {
		t.Errorf("%d audit entries, want %d", got, n)
	}
}

// With the pending check off, a reject overwrites an approved action. The state check is what stops it.
func TestStateCheckMutation(t *testing.T) {
	gw, mux := legacySeededGateway(t)
	gw.actions.skipStateCheck = true
	send(mux, "POST", "/v1/actions/act-1/approve", "operator-bob", "", http.Header{"If-Match": {currentETag(mux, "act-1")}})
	rec := send(mux, "POST", "/v1/actions/act-1/reject", "operator-alice", "", nil)
	if rec.Code != 200 || outcomeOf(gw, "act-1") != "rejected" {
		t.Fatalf("mutation did not take effect (%d %q): the state check tests prove nothing", rec.Code, outcomeOf(gw, "act-1"))
	}
	// The suite detects it: the guarded behavior asserted by TestRejectWithoutIfMatchCannotOverwriteApproved is gone.
}

// slowPrecheck makes the window between the If-Match check and the change wide.
func slowPrecheck(gw *Gateway) {
	gw.overrides.afterPrecheck = func() { time.Sleep(30 * time.Millisecond) }
}

// Two requests with the same ETag: with the shared lock the second sees the new ETag (412).
// Without it both pass the check and the second one is stopped late by the state check (409).
func TestSharedLockSerializesETagCheck(t *testing.T) {
	codes := sameETagRace(t, false)
	if codes[200] != 1 || codes[412] != 1 {
		t.Errorf("with the lock: %v, want one 200 and one 412", codes)
	}
}

func TestSharedLockMutation(t *testing.T) {
	codes := sameETagRace(t, true)
	if codes[412] != 0 || codes[409] != 1 {
		t.Fatalf("mutation did not change the outcome: %v. The lock test proves nothing", codes)
	}
}

func sameETagRace(t *testing.T, skipLock bool) map[int]int {
	gw, mux := legacySeededGateway(t)
	gw.overrides.skipLock = skipLock
	slowPrecheck(gw)
	etag := currentETag(mux, "act-1")
	var mu sync.Mutex
	codes := map[int]int{}
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c := send(mux, "POST", "/v1/actions/act-1/approve", "operator-bob", "", http.Header{"If-Match": {etag}}).Code
			mu.Lock()
			codes[c]++
			mu.Unlock()
		}()
	}
	wg.Wait()
	return codes
}

func TestValidateCursorKey(t *testing.T) {
	strong := "Zk3vQ9xT1mWp7LdR5sYb2NcH8aFgJe4U"
	for _, tc := range []struct {
		name string
		key  string
		want error
	}{
		{"unset", "", ErrCursorKeyUnset},
		{"short", "Zk3vQ9xT1mWp7LdR5sYb2NcH8aFgJe4", ErrCursorKeyTooShort},
		{"one byte repeated", strings.Repeat("k", 40), ErrCursorKeyWeak},
		{"zeros", strings.Repeat("0", 32), ErrCursorKeyWeak},
		{"period 2", strings.Repeat("ab", 20), ErrCursorKeyWeak},
		{"period 4", strings.Repeat("a1B2", 10), ErrCursorKeyWeak},
		{"changeme", strings.Repeat("changeme", 4), ErrCursorKeyWeak},
		{"CHANGEME upper", strings.Repeat("CHANGEME", 4), ErrCursorKeyWeak},
		{"change-me", strings.Repeat("change-me", 4), ErrCursorKeyWeak},
		{"password", strings.Repeat("Password", 5), ErrCursorKeyWeak},
		{"secret cut short", strings.Repeat("secret", 6)[:35], ErrCursorKeyWeak},
		{"qwerty", strings.Repeat("qwerty", 6), ErrCursorKeyWeak},
		{"placeholder", strings.Repeat("placeholder", 3), ErrCursorKeyWeak},
		{"few distinct, long period", strings.Repeat("abcdefgh", 8), ErrCursorKeyWeak},
		{"strong", strong, nil},
		{"sequence of 16", "0123456789abcdef0123456789abcdef", nil},
	} {
		err := ValidateCursorKey([]byte(tc.key))
		if !errors.Is(err, tc.want) && !(tc.want == nil && err == nil) {
			t.Errorf("%s: %v, want %v", tc.name, err, tc.want)
		}
		if err != nil && tc.key != "" && strings.Contains(err.Error(), tc.key) {
			t.Errorf("%s: the error echoes the key", tc.name)
		}
		if got := newCursorCodec([]byte(tc.key)) != nil; got != (tc.want == nil) {
			t.Errorf("%s: codec built=%v", tc.name, got)
		}
	}
}

func TestStrongRandomCursorKeysAlwaysPass(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		raw := rapid.SliceOfN(rapid.Byte(), 32, 32).Draw(rt, "raw")
		for name, key := range map[string]string{
			"hex": hex.EncodeToString(raw), "base64": base64.StdEncoding.EncodeToString(raw),
			"base64url": base64.RawURLEncoding.EncodeToString(raw),
		} {
			// Random draws can be weak by chance (all bytes equal). Skip degenerate draws.
			if distinctBytes(raw) < 16 || hasPeriod(raw, 4) || shannonEntropy(raw) < 3.5 {
				rt.Skip()
			}
			if err := ValidateCursorKey([]byte(key)); err != nil {
				rt.Fatalf("%s key refused: %v", name, err)
			}
		}
	})
	for i := 0; i < 2000; i++ {
		raw := make([]byte, 32)
		_, _ = rand.Read(raw)
		for _, key := range []string{hex.EncodeToString(raw), base64.StdEncoding.EncodeToString(raw)} {
			if err := ValidateCursorKey([]byte(key)); err != nil {
				t.Fatalf("crypto/rand key refused: %v", err)
			}
		}
	}
}

// The entropy floor must have wide margin under random keys. 100000 draws, three encodings.
func TestEntropyFloorNeverRejectsRandomKeys(t *testing.T) {
	lowest := 99.0
	for i := 0; i < 100000; i++ {
		raw := make([]byte, 32)
		_, _ = rand.Read(raw)
		for _, key := range []string{hex.EncodeToString(raw), base64.StdEncoding.EncodeToString(raw), base64.RawURLEncoding.EncodeToString(raw)} {
			if e := shannonEntropy([]byte(key)); e < lowest {
				lowest = e
			}
			if err := ValidateCursorKey([]byte(key)); err != nil {
				t.Fatalf("random key refused: %v", err)
			}
		}
	}
	if lowest < minCursorKeyEntropy+0.5 {
		t.Errorf("lowest random key entropy %.2f is too close to the floor %.1f", lowest, minCursorKeyEntropy)
	}
}

// 16 distinct bytes, no short period and no placeholder, but one byte dominates.
func TestCursorKeyWithSkewedBytesIsRefused(t *testing.T) {
	key := strings.Repeat("a", 25) + "bcdefghijklmnop"
	if distinctBytes([]byte(key)) < minCursorKeyDistinct {
		t.Fatal("test key must pass the distinct check")
	}
	if err := ValidateCursorKey([]byte(key)); !errors.Is(err, ErrCursorKeyWeak) || !strings.Contains(err.Error(), "entropy") {
		t.Errorf("skewed key: %v", err)
	}
}

// Documented limit: the check is not proof of entropy. A readable key can pass.
func TestCursorKeyCheckIsOnlyASanityCheck(t *testing.T) {
	if err := ValidateCursorKey([]byte("abcdefghijklmnopqrstuvwxyz012345")); err != nil {
		t.Errorf("documented as passing: %v", err)
	}
}

func TestGatewayReportsWhyTheCursorKeyWasRefused(t *testing.T) {
	gw := NewGateway()
	for key, want := range map[string]error{"": ErrCursorKeyUnset, "short": ErrCursorKeyTooShort, strings.Repeat("x", 40): ErrCursorKeyWeak} {
		if gw.SetCursorKey([]byte(key)) {
			t.Errorf("accepted %q", key)
		}
		if err := gw.CursorKeyProblem(); !errors.Is(err, want) {
			t.Errorf("problem %v, want %v", err, want)
		}
	}
	if !gw.SetCursorKey(testCursorKey) || gw.CursorKeyProblem() != nil {
		t.Error("strong key refused")
	}
	// A weak key keeps the paginated routes fail-closed (503).
	gw2, mux := legacySeededGateway(t)
	gw2.SetCursorKey([]byte(strings.Repeat("changeme", 4)))
	if rec := send(mux, "GET", "/v1/actions", "viewer-vic", "", nil); rec.Code != 503 {
		t.Errorf("weak key: %d, want 503", rec.Code)
	}
}

// With the entropy check off, a weak key is accepted. The check is what refuses it.
func TestCursorKeyEntropyMutation(t *testing.T) {
	allowWeakCursorKeyForTest = true
	defer func() { allowWeakCursorKeyForTest = false }()
	if newCursorCodec([]byte(strings.Repeat("changeme", 4))) == nil {
		t.Fatal("mutation did not take effect: the entropy tests prove nothing")
	}
}

// Legacy /api/overrides and /v1 approve race on the same actions through the HTTP routes.
// Exactly one wins each action and exactly one audit entry exists. Run under -race.
func TestConcurrentLegacyVersusV1DecisionOnSameAction(t *testing.T) {
	const n = 30
	gw, mux := raceGateway(t, n)
	var wg sync.WaitGroup
	var legacyWins, v1Wins atomic.Int32
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("p-%d", i)
		etag := currentETag(mux, id)
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			switch c := legacyDecision(mux, "operator-alice", "approve", id).Code; c {
			case 200:
				legacyWins.Add(1)
			case 409:
			default:
				t.Errorf("legacy status %d", c)
			}
		}()
		go func() {
			defer wg.Done()
			<-start
			switch c := send(mux, "POST", "/v1/actions/"+id+"/approve", "operator-bob", "", http.Header{"If-Match": {etag}}).Code; c {
			case 200:
				v1Wins.Add(1)
			case 409, 412:
			default:
				t.Errorf("v1 status %d", c)
			}
		}()
	}
	close(start)
	wg.Wait()
	if legacyWins.Load()+v1Wins.Load() != n {
		t.Errorf("legacy wins %d, v1 wins %d, want %d decisions in total", legacyWins.Load(), v1Wins.Load(), n)
	}
	if got := len(overrideEntries(gw, "approve")); got != n {
		t.Errorf("%d approve audit entries, want %d", got, n)
	}
	for i := 0; i < n; i++ {
		if got := outcomeOf(gw, fmt.Sprintf("p-%d", i)); got != "success" {
			t.Errorf("p-%d outcome %q", i, got)
		}
	}
}
