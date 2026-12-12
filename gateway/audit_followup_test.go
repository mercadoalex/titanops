package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"testing"
	"time"
)

// Audit ring follow-ups: pause/resume floods, stable pagination ids across eviction.

// checkControlFlood records approvals, an autonomous action and a rejection, then a
// pause/resume flood far beyond capacity. None of them may be evicted.
func checkControlFlood(r reporter, s *AuditStore) {
	ctx := context.Background()
	const approvals = 8
	for i := 0; i < approvals; i++ {
		s.RecordOverride(ctx, OverrideRequest{ModuleID: "earthworm", Operation: "approve", OperatorID: "alice"}, "success")
	}
	s.RecordOverride(ctx, OverrideRequest{ModuleID: "earthworm", Operation: "reject", OperatorID: "alice"}, "rejected")
	s.RecordAction(ctx, AutonomousAction{Module: "tlapix", ActionType: "isolate", Outcome: "failed", Timestamp: time.Now()})
	for i := 0; i < s.Capacity()*5; i++ {
		op, outcome := "pause", "paused"
		if i%2 == 1 {
			op, outcome = "resume", "resumed"
		}
		s.RecordOverride(ctx, OverrideRequest{ModuleID: "earthworm", Operation: op, OperatorID: "bob"}, outcome)
	}
	all := s.All(ctx)
	if got := countOutcome(all, "success"); got != approvals {
		r.Errorf("approve entries kept: %d, want %d", got, approvals)
	}
	if countOutcome(all, "rejected") != 1 || countOutcome(all, "failed") != 1 {
		r.Errorf("reject or autonomous entry evicted")
	}
	if got := countOutcome(all, "paused") + countOutcome(all, "resumed"); got == 0 || got > s.controlCap() {
		r.Errorf("pause/resume entries kept: %d, sub-cap %d", got, s.controlCap())
	}
	if len(all) > s.Capacity() {
		r.Errorf("store holds %d, cap %d", len(all), s.Capacity())
	}
}

func TestAuditControlFloodDoesNotEvictApprovals(t *testing.T) {
	c := &collector{}
	checkControlFlood(c, NewAuditStore(WithAuditCapacity(40)))
	for _, m := range c.msgs {
		t.Error(m)
	}
}

func TestMutation_ControlCapGuardBites(t *testing.T) {
	s := NewAuditStore(WithAuditCapacity(40))
	s.skipControlCap = true
	c := &collector{}
	checkControlFlood(c, s)
	if len(c.msgs) == 0 {
		t.Fatal("without the pause/resume sub-cap the flood check must fail")
	}
}

// Eviction order when full: denied, then pause/resume, then the rest.
func TestAuditEvictionOrder(t *testing.T) {
	s := NewAuditStore(WithAuditCapacity(20)) // 19 real slots, denied cap 4, control cap 4
	ctx := context.Background()
	s.RecordOverride(ctx, OverrideRequest{Operation: "approve"}, "success")
	s.RecordOverride(ctx, OverrideRequest{Operation: "pause"}, "paused")
	s.RecordDenied(ctx, "id", ScopeAuditRead, "pauseModule", "m", "r")
	for i := 0; s.all.Len() < s.realCap(); i++ {
		s.RecordOverride(ctx, OverrideRequest{Operation: fmt.Sprintf("op-%d", i)}, "success")
	}
	s.RecordOverride(ctx, OverrideRequest{Operation: "next-1"}, "success")
	if countOutcome(s.All(ctx), OutcomeDenied) != 0 || countOutcome(s.All(ctx), "paused") != 1 {
		t.Fatal("the denied entry must go first")
	}
	s.RecordOverride(ctx, OverrideRequest{Operation: "next-2"}, "success")
	if countOutcome(s.All(ctx), "paused") != 0 || countOutcome(s.All(ctx), "success") != s.realCap() {
		t.Fatal("the pause entry must go second, before any approval")
	}
	s.RecordOverride(ctx, OverrideRequest{Operation: "next-3"}, "success")
	if all := s.All(ctx); all[1].ActionType == "approve" {
		t.Fatal("the oldest approval must go third")
	}
}

func TestAuditSeqIsMonotonicAndSurvivesEviction(t *testing.T) {
	s := NewAuditStore(WithAuditCapacity(10))
	ctx := context.Background()
	for i := 0; i < 30; i++ {
		s.RecordAction(ctx, AutonomousAction{ActionType: fmt.Sprintf("a-%d", i), Timestamp: time.Unix(1000, 0)})
	}
	all := s.All(ctx)
	if all[0].Seq != 0 {
		t.Errorf("marker seq %d, want 0", all[0].Seq)
	}
	for _, e := range all[1:] {
		var want uint64
		fmt.Sscanf(e.ActionType, "a-%d", &want)
		if e.Seq != want+1 {
			t.Errorf("%s has seq %d, want %d", e.ActionType, e.Seq, want+1)
		}
	}
}

type auditPage struct {
	Items []struct {
		ActionType string `json:"action_type"`
	} `json:"items"`
	NextCursor string `json:"next_cursor"`
}

func fetchAuditPage(t *testing.T, mux http.Handler, sort, cursor string) (types []string, next string) {
	t.Helper()
	target := "/v1/audit-entries?page_size=5&sort=" + sort
	if cursor != "" {
		target += "&cursor=" + url.QueryEscape(cursor)
	}
	rec := send(mux, "GET", target, "viewer-vic", "", nil)
	if rec.Code != 200 {
		t.Fatalf("%s: %d %s", target, rec.Code, rec.Body.String())
	}
	var p auditPage
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	for _, it := range p.Items {
		types = append(types, it.ActionType)
	}
	return types, p.NextCursor
}

// Every entry has the same timestamp, so the tie-break id decides the order. A cursor held
// across an eviction must neither repeat nor skip a row. preEvict controls whether the
// marker is already part of the first page.
func TestAuditPaginationAcrossEviction(t *testing.T) {
	for _, preEvict := range []bool{false, true} {
		t.Run(fmt.Sprintf("marker_in_first_page=%v", preEvict), func(t *testing.T) {
			gw, mux := seededGateway(t)
			gw.audit = NewAuditStore(WithAuditCapacity(24)) // 23 real slots
			ctx := context.Background()
			ts := time.Unix(1_700_000_000, 0)
			rec := func(name string) {
				gw.audit.RecordAction(ctx, AutonomousAction{Module: "m", ActionType: name, Outcome: "success", Timestamp: ts})
			}
			n := 12
			if preEvict {
				n = 30 // evicts 7 before the first page
			}
			for i := 0; i < n; i++ {
				rec(fmt.Sprintf("a-%02d", i))
			}
			first, cursor := fetchAuditPage(t, mux, "time", "")
			if cursor == "" || len(first) != 5 {
				t.Fatalf("first page %v cursor %q", first, cursor)
			}
			if preEvict && first[0] != AuditEvictedAction {
				t.Fatalf("marker not first: %v", first)
			}
			before := gw.audit.Evicted()
			for i := 0; i < 20; i++ { // evicts well past the rows already served
				rec(fmt.Sprintf("b-%02d", i))
			}
			if gw.audit.Evicted() <= before {
				t.Fatal("no eviction between the pages")
			}
			got := append([]string(nil), first...)
			for cursor != "" {
				var page []string
				page, cursor = fetchAuditPage(t, mux, "time", cursor)
				got = append(got, page...)
			}
			// Expected: the first page, then every kept entry after the last served one,
			// in recording order, each exactly once.
			last := first[len(first)-1]
			var want []string
			want = append(want, first...)
			seen := false
			for _, e := range gw.audit.All(ctx)[1:] {
				if seen {
					want = append(want, e.ActionType)
				}
				if e.ActionType == last {
					seen = true
				}
			}
			if !seen { // the last served row was itself evicted: everything kept is newer
				want = append([]string(nil), first...)
				for _, e := range gw.audit.All(ctx)[1:] {
					want = append(want, e.ActionType)
				}
			}
			if fmt.Sprint(got) != fmt.Sprint(want) {
				t.Errorf("pages across eviction:\n got  %v\nwant %v", got, want)
			}
			dup := map[string]bool{}
			for _, g := range got {
				if dup[g] {
					t.Errorf("%s repeated", g)
				}
				dup[g] = true
			}
		})
	}
}
