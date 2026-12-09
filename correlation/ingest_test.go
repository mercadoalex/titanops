package correlation

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	events "github.com/mercadoalex/titanops/shared/titanops-events"
	export "github.com/mercadoalex/titanops/shared/titanops-export"
	"pgregory.net/rapid"
)

var reV7 = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

// rawBody returns CloudEvents JSON bytes for ev. mutate, if not nil, edits the decoded JSON
// object before it is encoded again, so a test can build input that the Go types would refuse.
func rawBody(t testing.TB, ev events.Event, mutate func(m map[string]any)) []byte {
	t.Helper()
	b, err := events.MarshalCloudEvent(ev)
	if err != nil {
		t.Fatalf("MarshalCloudEvent: %v", err)
	}
	if mutate == nil {
		return b
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	mutate(m)
	out, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return out
}

func newTestEngine(t fataler, threshold int, exec ActionExecutor, exp export.Exporter) *Engine {
	t.Helper()
	cfg := DefaultConfig()
	cfg.ConfidenceThreshold = threshold
	cfg.AutoActions = []AutoActionConfig{{Type: "isolate_pod", Enabled: true}}
	e, err := NewEngine(cfg, exp, exec)
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	return e
}

func windowLen(e *Engine) int {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return len(e.events)
}

func storedEvents(e *Engine) []events.Event {
	e.mu.RLock()
	defer e.mu.RUnlock()
	var out []events.Event
	for _, te := range e.events {
		out = append(out, te.Event)
	}
	return out
}

func dataOf(m map[string]any) map[string]any { return m["data"].(map[string]any) }

func TestIngestCloudEvent_InternalClaimInBodyIsNeverStored(t *testing.T) {
	ctx := context.Background()
	ev := mk("tlapix", "node-1", "pod-a", "default", "cert_expiring", time.Now(), "high")
	body := rawBody(t, ev, nil)
	if !strings.Contains(string(body), `"trust_level":"internal"`) {
		t.Fatalf("test body must claim internal: %s", body)
	}
	for name, id := range map[string]events.Identity{
		"unauthenticated": {},
		"authenticated":   {Authenticated: true, Module: "tlapix", Instance: "pod-a"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newTestEngine(t, 80, nil, nil)
			if err := e.IngestCloudEvent(ctx, body, id); err != nil {
				t.Fatalf("IngestCloudEvent: %v", err)
			}
			got := storedEvents(e)
			if len(got) != 1 {
				t.Fatalf("stored %d events, want 1", len(got))
			}
			if got[0].TrustLevel == events.TrustInternal {
				t.Fatal("a wire event was stored with trust_level internal")
			}
		})
	}
}

func TestIngestWire_RejectsInternalAfterIdentity(t *testing.T) {
	// ApplyIdentity always rewrites the trust level, so the internal claim cannot survive. This
	// pins that the stored value is the one the identity gives, for both identity kinds.
	e := newTestEngine(t, 80, nil, nil)
	ev := mk("tlapix", "node-1", "", "default", "x", time.Now(), "high")
	if err := e.IngestWire(context.Background(), ev, events.Identity{}); err != nil {
		t.Fatal(err)
	}
	if got := storedEvents(e)[0].TrustLevel; got != events.TrustUnauthenticated {
		t.Fatalf("trust = %q, want unauthenticated", got)
	}
}

func TestIngestCloudEvent_SpoofedModuleStaysUnauthenticated(t *testing.T) {
	e := newTestEngine(t, 80, nil, nil)
	// Claims to be earthworm, sent by an anonymous caller.
	body := rawBody(t, mk("earthworm", "node-1", "", "default", "heartbeat_missed", time.Now(), "high"), nil)
	if err := e.IngestCloudEvent(context.Background(), body, events.Identity{}); err != nil {
		t.Fatalf("IngestCloudEvent: %v", err)
	}
	got := storedEvents(e)[0]
	if got.TrustLevel != events.TrustUnauthenticated {
		t.Fatalf("trust = %q, want unauthenticated", got.TrustLevel)
	}
}

func TestIngestCloudEvent_IdentityOverridesBodyModuleAndInstance(t *testing.T) {
	e := newTestEngine(t, 80, nil, nil)
	ev := mk("earthworm", "node-1", "", "default", "heartbeat_missed", time.Now(), "high")
	ev.Source.Instance = "other-pod"
	body := rawBody(t, ev, nil)
	id := events.Identity{Authenticated: true, Module: "tlapix", Instance: "pod-a"}
	if err := e.IngestCloudEvent(context.Background(), body, id); err != nil {
		t.Fatalf("IngestCloudEvent: %v", err)
	}
	got := storedEvents(e)[0]
	if got.Source.Module != "tlapix" || got.Source.Instance != "pod-a" {
		t.Fatalf("source = %+v, want tlapix/pod-a", got.Source)
	}
	if got.TrustLevel != events.TrustChannelAuthenticated {
		t.Fatalf("trust = %q, want channel_authenticated", got.TrustLevel)
	}
}

func TestIngestCloudEvent_RejectsHostileInputWithoutStateChange(t *testing.T) {
	valid := mk("tlapix", "node-1", "pod-a", "default", "cert_expiring", time.Now(), "high")
	cases := map[string][]byte{
		"secret looking attribute": rawBody(t, valid, func(m map[string]any) {
			dataOf(m)["evidence"] = []any{map[string]any{"kind": "note", "attributes": map[string]any{"api_key": "abc"}}}
		}),
		"secret looking value": rawBody(t, valid, func(m map[string]any) {
			dataOf(m)["evidence"] = []any{map[string]any{"kind": "note", "summary": "token=abcd1234efgh"}}
		}),
		"oversize summary": rawBody(t, valid, func(m map[string]any) {
			dataOf(m)["evidence"] = []any{map[string]any{"kind": "note", "summary": strings.Repeat("a", 2000)}}
		}),
		"control characters": rawBody(t, valid, func(m map[string]any) {
			dataOf(m)["evidence"] = []any{map[string]any{"kind": "note", "summary": "line1\nline2\u202e"}}
		}),
		"bad id":                      rawBody(t, valid, func(m map[string]any) { m["id"] = "inc-1234567890" }),
		"event older than the window": rawBody(t, mk("tlapix", "node-1", "pod-a", "default", "old", time.Now().Add(-3*time.Hour), "high"), nil),
		"event from the future":       rawBody(t, mk("tlapix", "node-1", "pod-a", "default", "soon", time.Now().Add(2*time.Hour), "high"), nil),
		"module outside the registry": rawBody(t, valid, func(m map[string]any) {
			dataOf(m)["source"] = map[string]any{"module": "evilmod"}
			m["source"] = "titanops://evilmod"
		}),
		"not json":      []byte("not json"),
		"trailing data": append(rawBody(t, valid, nil), []byte(` {}`)...),
		"empty":         nil,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			e := newTestEngine(t, 80, nil, nil)
			e.dedup = newDedupCache(5 * time.Second)
			err := e.IngestCloudEvent(context.Background(), body, events.Identity{Authenticated: true, Module: "tlapix"})
			if err == nil {
				t.Fatal("expected the body to be rejected")
			}
			if n := windowLen(e); n != 0 {
				t.Fatalf("window has %d events after a rejected body", n)
			}
			if n := e.dedup.Len(); n != 0 {
				t.Fatalf("dedup cache has %d entries after a rejected body", n)
			}
			if strings.Contains(err.Error(), "abcd1234efgh") {
				t.Fatalf("error echoes the rejected value: %v", err)
			}
		})
	}
}

func TestIngest_RejectsNonInternalAndInvalidEvents(t *testing.T) {
	ctx := context.Background()
	for _, tl := range []events.TrustLevel{events.TrustUnauthenticated, events.TrustChannelAuthenticated, "", "bogus"} {
		e := newTestEngine(t, 80, nil, nil)
		ev := mk("tlapix", "node-1", "", "default", "x", time.Now(), "high")
		ev.TrustLevel = tl
		if err := e.Ingest(ctx, ev); err == nil {
			t.Fatalf("Ingest accepted trust level %q", tl)
		}
		if windowLen(e) != 0 {
			t.Fatalf("window changed after rejecting trust level %q", tl)
		}
	}
	e := newTestEngine(t, 80, nil, nil)
	ev := mk("tlapix", "node-1", "", "default", "x", time.Now(), "high")
	ev.ID = "inc-1"
	if err := e.Ingest(ctx, ev); err == nil || windowLen(e) != 0 {
		t.Fatalf("Ingest accepted an internal event with a bad id (err=%v)", err)
	}
}

func TestSpoofingGuard_UnauthenticatedEventsNeverExecuteAction(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	earth := rawBody(t, mk("earthworm", "node-1", "pod-a", "default", "anomaly", now, "high"), nil)
	tla := rawBody(t, mk("tlapix", "node-1", "pod-a", "default", "cert_issue", now.Add(time.Second), "high"), nil)

	run := func(t *testing.T, ids [2]events.Identity) (*RecordingExecutor, CorrelatedIncident) {
		rec := &RecordingExecutor{}
		e := newTestEngine(t, 30, rec, nil)
		if err := e.IngestCloudEvent(ctx, earth, ids[0]); err != nil {
			t.Fatal(err)
		}
		if err := e.IngestCloudEvent(ctx, tla, ids[1]); err != nil {
			t.Fatal(err)
		}
		incs, err := e.Correlate(ctx)
		if err != nil || len(incs) != 1 {
			t.Fatalf("Correlate = %d incidents, err %v", len(incs), err)
		}
		return rec, incs[0]
	}

	t.Run("two unauthenticated claims", func(t *testing.T) {
		rec, inc := run(t, [2]events.Identity{{}, {}})
		if inc.ConfidenceScore < 30 {
			t.Fatalf("confidence %d: the incident should still be scored", inc.ConfidenceScore)
		}
		if inc.ActionExecuted || len(rec.Executed) != 0 {
			t.Fatal("an auto-action ran on unauthenticated claims")
		}
		if !strings.Contains(inc.Narrative, "unauthenticated") {
			t.Fatalf("narrative does not say the sources are unauthenticated: %s", inc.Narrative)
		}
		if len(inc.TrustedModules) != 0 || inc.ModuleTrust["earthworm"] != events.TrustUnauthenticated {
			t.Fatalf("trust not recorded: %v %v", inc.ModuleTrust, inc.TrustedModules)
		}
	})
	t.Run("one authenticated and one unauthenticated", func(t *testing.T) {
		rec, inc := run(t, [2]events.Identity{{Authenticated: true, Module: "earthworm"}, {}})
		if inc.ActionExecuted || len(rec.Executed) != 0 {
			t.Fatal("an auto-action ran with only one authenticated module")
		}
	})
	t.Run("two authenticated modules", func(t *testing.T) {
		rec, inc := run(t, [2]events.Identity{{Authenticated: true, Module: "earthworm"}, {Authenticated: true, Module: "tlapix"}})
		if !inc.ActionExecuted || len(rec.Executed) != 1 {
			t.Fatal("expected the action to run for two authenticated modules")
		}
		if strings.Contains(inc.Narrative, "unauthenticated") {
			t.Fatalf("narrative should not carry the unauthenticated note: %s", inc.Narrative)
		}
	})
	t.Run("one authenticated identity cannot be two modules", func(t *testing.T) {
		// Both bodies come from the same module identity: ApplyIdentity forces the module, so
		// the group has one module and no incident.
		e := newTestEngine(t, 30, &RecordingExecutor{}, nil)
		id := events.Identity{Authenticated: true, Module: "earthworm"}
		if err := e.IngestCloudEvent(ctx, earth, id); err != nil {
			t.Fatal(err)
		}
		if err := e.IngestCloudEvent(ctx, tla, id); err != nil {
			t.Fatal(err)
		}
		if incs, _ := e.Correlate(ctx); len(incs) != 0 {
			t.Fatalf("got %d incidents from one module", len(incs))
		}
	})
	t.Run("two internal events", func(t *testing.T) {
		rec := &RecordingExecutor{}
		e := newTestEngine(t, 30, rec, nil)
		_ = e.Ingest(ctx, mk("earthworm", "node-1", "pod-a", "default", "anomaly", now, "high"))
		_ = e.Ingest(ctx, mk("tlapix", "node-1", "pod-a", "default", "cert_issue", now, "high"))
		incs, _ := e.Correlate(ctx)
		if len(incs) != 1 || !incs[0].ActionExecuted || len(rec.Executed) != 1 {
			t.Fatal("expected the action to run for two internal events")
		}
		if len(incs[0].TrustedModules) != 2 {
			t.Fatalf("trusted modules = %v", incs[0].TrustedModules)
		}
	})
}

func TestDedup_UnauthenticatedClaimCannotHideAuthenticatedEvent(t *testing.T) {
	ctx := context.Background()
	rec := &RecordingExecutor{}
	cfg := DefaultConfig()
	cfg.ConfidenceThreshold = 30
	cfg.DedupWindow = 5 * time.Second
	e, err := NewEngine(cfg, nil, rec)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	// An attacker claims earthworm first with the same module, type and node.
	spoof := mk("earthworm", "node-1", "pod-a", "default", "anomaly", now, "high")
	if err := e.IngestWire(ctx, spoof, events.Identity{}); err != nil {
		t.Fatal(err)
	}
	real := mk("earthworm", "node-1", "pod-a", "default", "anomaly", now, "high")
	if err := e.IngestWire(ctx, real, events.Identity{Authenticated: true, Module: "earthworm"}); err != nil {
		t.Fatal(err)
	}
	if err := e.IngestWire(ctx, mk("tlapix", "node-1", "pod-a", "default", "cert", now, "high"), events.Identity{Authenticated: true, Module: "tlapix"}); err != nil {
		t.Fatal(err)
	}
	// A second unauthenticated copy is a duplicate of the authenticated one and is dropped.
	if err := e.IngestWire(ctx, mk("earthworm", "node-1", "pod-a", "default", "anomaly", now, "high"), events.Identity{}); err != nil {
		t.Fatal(err)
	}
	if n := windowLen(e); n != 3 {
		t.Fatalf("window has %d events, want 3", n)
	}
	incs, _ := e.Correlate(ctx)
	if len(incs) != 1 || !incs[0].ActionExecuted {
		t.Fatal("the authenticated earthworm event was hidden by the unauthenticated claim")
	}
}

// fakeExporter records exported events.
type fakeExporter struct{ got []events.Event }

func (f *fakeExporter) Export(_ context.Context, ev events.Event) []export.ExportResult {
	f.got = append(f.got, ev)
	return nil
}
func (f *fakeExporter) BufferStatus() map[string]export.BufferInfo { return nil }

func TestEmit_IncidentAndActionFailureAreValidInternalEvents(t *testing.T) {
	ctx := context.Background()
	fx := &fakeExporter{}
	e := newTestEngine(t, 30, &FailingExecutor{Err: errTest("boom\nwith newline")}, fx)
	now := time.Now()
	_ = e.Ingest(ctx, mk("earthworm", "node-1", "pod-a", "default", "anomaly", now, "high"))
	_ = e.Ingest(ctx, mk("tlapix", "node-1", "pod-a", "default", "cert_issue", now, "critical"))
	incs, err := e.Correlate(ctx)
	if err != nil || len(incs) != 1 {
		t.Fatalf("Correlate: %v %d", err, len(incs))
	}
	if incs[0].ActionError == "" {
		t.Fatal("expected an action error")
	}
	if len(fx.got) != 2 {
		t.Fatalf("exported %d events, want the action failure and the incident", len(fx.got))
	}
	byType := map[string]events.Event{}
	for _, ev := range fx.got {
		if err := events.Check(ev, events.Options{}); err != nil {
			t.Fatalf("exported event %s fails Check: %v", ev.Type, err)
		}
		if ev.TrustLevel != events.TrustInternal || ev.Source.Module != "correlation" || !reV7.MatchString(ev.ID) {
			t.Fatalf("bad exported event: %+v", ev)
		}
		byType[ev.Type] = ev
	}
	inc, ok := byType[events.IncidentType]
	if !ok || inc.ID != incs[0].IncidentID || inc.Severity != events.SeverityCritical {
		t.Fatalf("incident event missing or wrong: %+v", inc)
	}
	fail, ok := byType[ActionFailureType]
	if !ok || fail.Severity != events.SeverityCritical {
		t.Fatalf("action failure event missing or wrong: %+v", fail)
	}
	if s := fail.Evidence[0].Summary; strings.ContainsAny(s, "\n\r") || !strings.Contains(s, "boom") {
		t.Fatalf("failure summary not cleaned: %q", s)
	}
}

type errTest string

func (e errTest) Error() string { return string(e) }

func TestToIncident_RejectsConfidenceOutOfRange(t *testing.T) {
	now := time.Now()
	base := CorrelatedIncident{
		IncidentID:         events.NewUUIDv7(),
		ContributingEvents: []events.Event{mk("earthworm", "n", "", "default", "a", now, "high"), mk("tlapix", "n", "", "default", "b", now, "high")},
		Narrative:          "x",
		DetectedAt:         now,
	}
	for _, c := range []int{-1, 101, 1000} {
		in := base
		in.ConfidenceScore = c
		if _, err := in.ToIncident(events.Options{}); err == nil {
			t.Fatalf("confidence %d accepted", c)
		}
	}
	for _, c := range []int{0, 50, 100} {
		in := base
		in.ConfidenceScore = c
		if _, err := in.ToIncident(events.Options{}); err != nil {
			t.Fatalf("confidence %d rejected: %v", c, err)
		}
	}
	bad := base
	bad.IncidentID = "inc-123"
	if _, err := bad.ToIncident(events.Options{}); err == nil {
		t.Fatal("a non UUID v7 incident id was accepted")
	}
}

func TestNarrative_UntrustedTextIsCleanAndBounded(t *testing.T) {
	now := time.Now()
	a := mk("ollinai", "n", "", "default", "deployment_risk", now, "high")
	a.Evidence = []events.Evidence{{Kind: EvidenceKindDeployment, Attributes: map[string]string{
		AttrService:   "svc\nINJECT\x1b[31m\u202e" + strings.Repeat("s", 5000),
		AttrCommitSHA: strings.Repeat("c", 5000),
		AttrDeployer:  "dep\r\nloyer",
		AttrRiskScore: "80",
	}}}
	b := mk("earthworm", "n", "", "default", "a", now, "high")
	b.Type = "earthworm.bad\ntype\x00"
	n := GenerateNarrative([]events.Event{a, b}, []string{"node"}, 70)
	n += unauthenticatedNote
	if len(n) > events.MaxSummaryLen {
		t.Fatalf("narrative is %d bytes", len(n))
	}
	for _, r := range n {
		if r < 0x20 || r == 0x7f || r == '\u202e' {
			t.Fatalf("control character %q in narrative", r)
		}
	}
	if !strings.Contains(n, "risk score 80") && len(n) < 900 {
		t.Fatalf("expected the risk score in a short narrative: %s", n)
	}
}

func TestRiskScoreFromEvidence(t *testing.T) {
	now := time.Now()
	mkRisk := func(score string) []events.Event {
		a := mk("ollinai", "n", "", "default", "deployment_risk", now, "high")
		if score != "" {
			a.Evidence = []events.Evidence{{Kind: EvidenceKindDeployment, Attributes: map[string]string{AttrRiskScore: score}}}
		}
		return []events.Event{a, mk("earthworm", "n", "", "default", "a", now, "high")}
	}
	base := CalculateConfidence(mkRisk(""), []string{"node"})
	for score, bonus := range map[string]int{"80": 16, "100": 20, "0": 0, "": 0, "abc": 0, "-5": 0, "8 0": 0, "99999": 0} {
		if got := CalculateConfidence(mkRisk(score), []string{"node"}) - base; got != bonus {
			t.Errorf("risk_score %q: bonus %d, want %d", score, got, bonus)
		}
	}
	// A wrong module or type must not earn the bonus.
	spoof := mkRisk("100")
	spoof[0].Source.Module = "tlapix"
	if CalculateConfidence(spoof, []string{"node"}) != base {
		t.Error("a non-ollinai event earned the deployment risk bonus")
	}
}

func TestProperty_IncidentIDsConfidenceAndEventsAreValid(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		mods := []string{"earthworm", "tlapix", "ebeecontrol", "quack"}
		n := rapid.IntRange(2, 40).Draw(t, "n")
		now := time.Now()
		e := newTestEngine(t, rapid.IntRange(1, 100).Draw(t, "threshold"), &RecordingExecutor{}, &fakeExporter{})
		exp := e.exporter.(*fakeExporter)
		for i := 0; i < n; i++ {
			ev := mk(rapid.SampledFrom(mods).Draw(t, "module"), "node-1", "", "default",
				rapid.StringMatching(`[a-z][a-z_]{2,10}`).Draw(t, "type"), now.Add(-time.Duration(i)*time.Second), "high")
			if rapid.Bool().Draw(t, "unauth") {
				if err := e.IngestWire(context.Background(), ev, events.Identity{}); err != nil {
					t.Fatalf("IngestWire: %v", err)
				}
			} else if err := e.Ingest(context.Background(), ev); err != nil {
				t.Fatalf("Ingest: %v", err)
			}
		}
		incs, err := e.Correlate(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		for _, inc := range incs {
			if inc.ConfidenceScore < 0 || inc.ConfidenceScore > 100 {
				t.Fatalf("confidence %d", inc.ConfidenceScore)
			}
			if !reV7.MatchString(inc.IncidentID) {
				t.Fatalf("incident id %q is not a UUID v7", inc.IncidentID)
			}
			if len(inc.Narrative) > events.MaxSummaryLen {
				t.Fatalf("narrative is %d bytes", len(inc.Narrative))
			}
			// The guard: an executed action needs two trusted modules.
			if inc.ActionExecuted && len(inc.TrustedModules) < MinTrustedModules {
				t.Fatalf("action executed with trusted modules %v", inc.TrustedModules)
			}
			in, err := inc.ToIncident(events.Options{})
			if err != nil {
				t.Fatalf("ToIncident: %v", err)
			}
			if err := events.Check(in.ToEvent(), events.Options{}); err != nil {
				t.Fatalf("ToEvent fails Check: %v", err)
			}
		}
		for _, ev := range exp.got {
			if err := events.Check(ev, events.Options{}); err != nil {
				t.Fatalf("exported %s fails Check: %v", ev.Type, err)
			}
		}
	})
}

// fataler is the part of testing.TB and rapid.T that the helpers use.
type fataler interface {
	Helper()
	Fatalf(format string, args ...any)
}

// ollinaiLegacy builds a legacy ollinai deployment_risk event and converts it like kernel.Emit.
func ollinaiRiskEvent(t *testing.T, at time.Time, risk int) events.Event {
	t.Helper()
	ev, err := export.FromLegacy(export.Event{
		Namespace: "default", Timestamp: at, Severity: "high", Module: "ollinai",
		EventType: "deployment_risk", Node: "node-1", Pod: "pod-a",
		Payload: []byte(fmt.Sprintf(`{"service":"checkout","risk_score":%d}`, risk)),
	}, export.LegacyOptions{})
	if err != nil {
		t.Fatalf("FromLegacy: %v", err)
	}
	return ev
}

func TestFromLegacyKeepsOllinAIDeploymentBonus(t *testing.T) {
	now := time.Now()
	ev := ollinaiRiskEvent(t, now, 100)
	other := ev
	other.Source.Module = "earthworm"
	other.Type = "earthworm.anomaly"
	with := CalculateConfidence([]events.Event{other, ev}, []string{"node"})
	ev.Evidence = nil
	without := CalculateConfidence([]events.Event{other, ev}, []string{"node"})
	if with-without != MaxDeploymentRiskBonus {
		t.Fatalf("bonus through FromLegacy = %d, want %d", with-without, MaxDeploymentRiskBonus)
	}
	if !strings.Contains(GenerateNarrative([]events.Event{other, ollinaiRiskEvent(t, now, 100)}, []string{"node"}, with), "checkout") {
		t.Fatal("narrative lost the deployment service")
	}
}

func TestConverterAndScorerShareDeploymentConventions(t *testing.T) {
	ev := ollinaiRiskEvent(t, time.Now(), 40)
	if !isDeploymentRisk(ev) || deploymentAttrs(ev)[AttrRiskScore] != "40" || deploymentAttrs(ev)[AttrService] != "checkout" {
		t.Fatalf("converter output does not match the scorer's conventions: %v", ev)
	}
}

// Two trusted modules sharing only a node score 20*2 + 10 (node) + 10 (close) = 60, below the
// threshold of 70. An unauthenticated ollinai event with risk 100 lifts the all-events score to
// 100 (third module, deployment bonus).
func TestScoreForActionIgnoresUnauthenticatedEvents(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	run := func(t *testing.T, ollinaiTrust events.TrustLevel) (*RecordingExecutor, CorrelatedIncident) {
		rec := &RecordingExecutor{}
		// Threshold sits above the two-module trusted score and below the all-event score.
		e := newTestEngine(t, 70, rec, nil)
		a := mk("earthworm", "node-1", "pod-a", "default", "anomaly", now, "high")
		b := mk("tlapix", "node-1", "pod-a", "default", "cert_issue", now.Add(time.Second), "high")
		o := ollinaiRiskEvent(t, now.Add(2*time.Second), 100)
		a.Subject = events.Subject{Node: "node-1"}
		b.Subject, o.Subject = a.Subject, a.Subject
		o.TrustLevel = events.TrustUnauthenticated
		idO := events.Identity{}
		if ollinaiTrust != events.TrustUnauthenticated {
			idO = events.Identity{Authenticated: true, Module: "ollinai"}
		}
		for _, in := range []struct {
			ev events.Event
			id events.Identity
		}{
			{a, events.Identity{Authenticated: true, Module: "earthworm"}},
			{b, events.Identity{Authenticated: true, Module: "tlapix"}},
			{o, idO},
		} {
			if err := e.IngestWire(ctx, in.ev, in.id); err != nil {
				t.Fatal(err)
			}
		}
		incs, err := e.Correlate(ctx)
		if err != nil || len(incs) != 1 {
			t.Fatalf("Correlate = %d, %v", len(incs), err)
		}
		return rec, incs[0]
	}
	rec, inc := run(t, events.TrustUnauthenticated)
	if inc.ConfidenceScore < 70 {
		t.Fatalf("test setup: all-event score %d should pass the threshold", inc.ConfidenceScore)
	}
	if inc.ActionExecuted || len(rec.Executed) != 0 {
		t.Fatal("an unauthenticated event lifted the score over the action threshold")
	}
	rec, inc = run(t, events.TrustChannelAuthenticated)
	if !inc.ActionExecuted || len(rec.Executed) != 1 {
		t.Fatal("with a trusted third event the action should run")
	}
}

func TestEmitIncidentLogsValidationFailure(t *testing.T) {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	exp := &fakeExporter{}
	e := newTestEngine(t, 30, nil, exp)
	e.idGen = func() string { return "not-a-uuid" }
	now := time.Now()
	for _, ev := range []events.Event{
		mk("earthworm", "node-1", "pod-a", "default", "anomaly", now, "high"),
		mk("tlapix", "node-1", "pod-a", "default", "cert_issue", now, "high"),
	} {
		if err := e.Ingest(context.Background(), ev); err != nil {
			t.Fatal(err)
		}
	}
	if incs, err := e.Correlate(context.Background()); err != nil || len(incs) != 1 {
		t.Fatalf("Correlate = %d, %v", len(incs), err)
	}
	if len(exp.got) != 0 {
		t.Fatal("an invalid incident was exported")
	}
	if !strings.Contains(buf.String(), "not exported") {
		t.Fatalf("no log line for the dropped incident: %q", buf.String())
	}
}
