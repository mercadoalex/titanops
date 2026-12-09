package export

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	events "github.com/mercadoalex/titanops/shared/titanops-events"
	"pgregory.net/rapid"
)

const (
	idV4 = "5f0c1e2a-7b3d-4c8e-9a1f-0d2b4c6e8f10"
	ts   = "2026-12-08T10:30:00.123Z"
)

func fixedLegacy() Event {
	return Event{
		Namespace: "production",
		Timestamp: time.Date(2026, 12, 8, 10, 30, 0, 123_000_000, time.UTC),
		Severity:  "high",
		Module:    "earthworm",
		EventType: "node_anomaly_detected",
		Payload:   []byte(`{"score":0.95}`),
		Node:      "worker-1",
		Pod:       "agent-abc123",
		EventID:   idV4,
		Labels:    map[string]string{"cluster": "prod-us-east", "team": "sre"},
	}
}

func TestFromLegacyMapsFields(t *testing.T) {
	e, err := FromLegacy(fixedLegacy(), LegacyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if e.ID != idV4 || e.Type != "earthworm.node_anomaly_detected" || e.Severity != events.SeverityHigh ||
		e.Source.Module != "earthworm" || e.TrustLevel != events.TrustInternal ||
		e.Subject != (events.Subject{Namespace: "production", Node: "worker-1", Pod: "agent-abc123"}) ||
		e.Time.Format(time.RFC3339Nano) != ts {
		t.Errorf("unexpected mapping: %+v", e)
	}
	if len(e.Evidence) != 1 || e.Evidence[0].Kind != LegacyPayloadKind ||
		e.Evidence[0].Attributes["payload_bytes"] != "14" || e.Evidence[0].Attributes["payload_truncated"] != "false" {
		t.Errorf("unexpected evidence: %+v", e.Evidence)
	}
}

func TestFromLegacyNonUUIDIDKeepsOriginalInLabel(t *testing.T) {
	l := fixedLegacy()
	l.EventID = "ew-1765189800123456789"
	e, err := FromLegacy(l, LegacyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if e.ID == l.EventID || e.Labels[LegacyEventIDLabel] != l.EventID {
		t.Fatalf("id=%q labels=%v", e.ID, e.Labels)
	}
	if e.ID[14] != '7' {
		t.Errorf("replacement id is not a UUID v7: %s", e.ID)
	}
	if back := ToLegacy(e); back.EventID != l.EventID || len(back.Labels) != 2 {
		t.Errorf("ToLegacy did not restore the id and labels: %+v", back)
	}
}

func TestFromLegacyEmptyIDGetsV7WithoutLabel(t *testing.T) {
	l := fixedLegacy()
	l.EventID = ""
	e, err := FromLegacy(l, LegacyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if e.ID[14] != '7' || e.Labels[LegacyEventIDLabel] != "" {
		t.Errorf("id=%q labels=%v", e.ID, e.Labels)
	}
}

func TestFromLegacyZeroTimestampBecomesNowUTC(t *testing.T) {
	l := fixedLegacy()
	l.Timestamp = time.Time{}
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.FixedZone("x", 3600))
	e, err := FromLegacy(l, LegacyOptions{Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if !e.Time.Equal(now) || e.Time.Location() != time.UTC {
		t.Errorf("time = %v", e.Time)
	}
}

func TestFromLegacyReservedLabelRejected(t *testing.T) {
	l := fixedLegacy()
	l.Labels = map[string]string{LegacyEventIDLabel: "x"}
	if _, err := FromLegacy(l, LegacyOptions{}); err == nil {
		t.Fatal("a caller-supplied legacy_event_id label must be rejected")
	}
}

// Mutation check at the edge: a module outside the registry and a bad severity must be
// rejected, and so must the other fields that the registry and events.Check own.
func TestFromLegacyRejectsAtTheEdge(t *testing.T) {
	cases := map[string]func(*Event){
		"module outside registry": func(e *Event) { e.Module = "rogue" },
		"empty module":            func(e *Event) { e.Module = "" },
		"bad severity":            func(e *Event) { e.Severity = "extreme" },
		"empty severity":          func(e *Event) { e.Severity = "" },
		"severity case":           func(e *Event) { e.Severity = "HIGH" },
		"empty event type":        func(e *Event) { e.EventType = "" },
		"event type with space":   func(e *Event) { e.EventType = "bad type" },
		"empty subject":           func(e *Event) { e.Namespace, e.Node, e.Pod = "", "", "" },
		"pod without namespace":   func(e *Event) { e.Namespace = "" },
		"bad namespace":           func(e *Event) { e.Namespace = "Prod_NS" },
		"label value with space":  func(e *Event) { e.Labels = map[string]string{"a": "b c"} },
		"secret label key":        func(e *Event) { e.Labels = map[string]string{"api_token": "x"} },
		"secret payload":          func(e *Event) { e.Payload = []byte("password=hunter2hunter2") },
		"bearer payload":          func(e *Event) { e.Payload = []byte("Authorization: Bearer abcdefghijklmnopqrstuvwx") },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			l := fixedLegacy()
			mutate(&l)
			e, err := FromLegacy(l, LegacyOptions{})
			if err == nil {
				t.Fatalf("accepted: %+v", e)
			}
			if !e.Time.IsZero() || e.ID != "" {
				t.Errorf("an event came back with the error: %+v", e)
			}
		})
	}
	// The unmodified event passes, so the cases above fail because of the mutation.
	if _, err := FromLegacy(fixedLegacy(), LegacyOptions{}); err != nil {
		t.Fatal(err)
	}
}

func TestFromLegacyErrorDoesNotEchoValues(t *testing.T) {
	l := fixedLegacy()
	l.Payload = []byte("password=hunter2hunter2")
	l.Labels = map[string]string{"x": "SECRET-LABEL-VALUE!"}
	_, err := FromLegacy(l, LegacyOptions{})
	if err == nil {
		t.Fatal("want error")
	}
	for _, leak := range []string{"hunter2", "SECRET-LABEL-VALUE"} {
		if strings.Contains(err.Error(), leak) {
			t.Errorf("error echoes %q: %v", leak, err)
		}
	}
}

func TestLegacyPayloadTruncatesOnRuneBoundary(t *testing.T) {
	// 1023 ASCII bytes then a 3-byte rune: byte 1024 falls inside the rune.
	p := strings.Repeat("a", 1023) + "\u2603" + "tail"
	l := fixedLegacy()
	l.Payload = []byte(p)
	e, err := FromLegacy(l, LegacyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	s := e.Evidence[0].Summary
	if len(s) != 1023 || !utf8.ValidString(s) || s != strings.Repeat("a", 1023) {
		t.Fatalf("summary len=%d valid=%v", len(s), utf8.ValidString(s))
	}
	if a := e.Evidence[0].Attributes; a["payload_truncated"] != "true" || a["payload_bytes"] != "1030" {
		t.Errorf("attributes: %v", a)
	}
	// Exactly at the limit is not truncated.
	l.Payload = []byte(strings.Repeat("b", 1024))
	e, err = FromLegacy(l, LegacyOptions{})
	if err != nil || len(e.Evidence[0].Summary) != 1024 || e.Evidence[0].Attributes["payload_truncated"] != "false" {
		t.Fatalf("1024 bytes: err=%v", err)
	}
	// The 64 KB maximum legacy payload converts.
	l.Payload = []byte(strings.Repeat("c", MaxPayloadSize))
	if e, err = FromLegacy(l, LegacyOptions{}); err != nil || len(e.Evidence[0].Summary) != 1024 {
		t.Fatalf("64 KB payload: err=%v", err)
	}
}

func TestLegacyPayloadStripsControlAndInvalidBytes(t *testing.T) {
	l := fixedLegacy()
	l.Payload = []byte("a\x00b\nc\td\u202ee\u200bf\xffg\u2028h\x7fi")
	e, err := FromLegacy(l, LegacyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := e.Evidence[0].Summary; got != "abcdefghi" {
		t.Errorf("summary = %q", got)
	}
	if back := ToLegacy(e); string(back.Payload) != "abcdefghi" {
		t.Errorf("ToLegacy payload = %q", back.Payload)
	}
}

func TestEmptyPayloadHasNoEvidence(t *testing.T) {
	l := fixedLegacy()
	l.Payload = nil
	e, err := FromLegacy(l, LegacyOptions{})
	if err != nil || len(e.Evidence) != 0 {
		t.Fatalf("err=%v evidence=%v", err, e.Evidence)
	}
}

// A rejected event must not reach a backend: the edge returns no event, so the caller has
// nothing to export.
func TestSecretPayloadIsNotExported(t *testing.T) {
	var sent int
	exp := NewMultiExporter(&mockBackend{name: "b", enabled: true, sendFn: func(context.Context, events.Event) error { sent++; return nil }})
	l := fixedLegacy()
	l.Payload = []byte(`api_key: sk-abcdefghijklmnopqrstuvwxyz`)
	if e, err := FromLegacy(l, LegacyOptions{}); err == nil {
		exp.Export(context.Background(), e)
	}
	if sent != 0 {
		t.Fatalf("a secret-looking payload reached the backend (%d sends)", sent)
	}
}

func TestToLegacyDashedModule(t *testing.T) {
	l := fixedLegacy()
	l.Module = "db-sensor-operator"
	l.EventType = "replica_lag"
	e, err := FromLegacy(l, LegacyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if e.Type != "db_sensor_operator.replica_lag" {
		t.Errorf("type = %q", e.Type)
	}
	if back := ToLegacy(e); back.Module != "db-sensor-operator" || back.EventType != "replica_lag" {
		t.Errorf("round trip: %+v", back)
	}
}

func genLegacy() *rapid.Generator[Event] {
	return rapid.Custom[Event](func(t *rapid.T) Event {
		e := Event{
			Namespace: rapid.SampledFrom([]string{"default", "kube-system", "titanops", "prod-1"}).Draw(t, "ns"),
			Timestamp: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(rapid.Int64Range(0, 1e12).Draw(t, "off"))),
			Severity:  rapid.SampledFrom([]string{"critical", "high", "medium", "low", "informational"}).Draw(t, "sev"),
			Module:    rapid.SampledFrom([]string{"tlapix", "earthworm", "ebeecontrol", "quack", "correlation", "ollinai", "db-sensor-operator"}).Draw(t, "mod"),
			EventType: rapid.StringMatching(`[a-z][a-z0-9_]{0,30}`).Draw(t, "type"),
			Payload:   []byte(rapid.StringMatching(`[a-zA-Z0-9 ]{0,200}`).Draw(t, "payload")),
			EventID:   rapid.SampledFrom([]string{"", idV4, "ew-1765189800123456789"}).Draw(t, "id"),
		}
		if rapid.Bool().Draw(t, "hasNode") {
			e.Node = rapid.SampledFrom([]string{"node-01", "worker-a"}).Draw(t, "node")
		}
		if rapid.Bool().Draw(t, "hasPod") {
			e.Pod = rapid.SampledFrom([]string{"app-pod-1", "web-frontend"}).Draw(t, "pod")
		}
		if rapid.Bool().Draw(t, "hasLabels") {
			e.Labels = map[string]string{"app": "titanops", "env": rapid.SampledFrom([]string{"test", "prod"}).Draw(t, "env")}
		}
		return e
	})
}

func TestPropertyLegacyRoundTrip(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		l := genLegacy().Draw(t, "legacy")
		e, err := FromLegacy(l, LegacyOptions{})
		if err != nil {
			t.Fatalf("valid legacy event rejected: %v", err)
		}
		if e.TrustLevel != events.TrustInternal {
			t.Fatalf("trust = %s", e.TrustLevel)
		}
		if err := events.Check(e, events.Options{Now: e.Time}); err != nil {
			t.Fatalf("converted event is not valid: %v", err)
		}
		b := ToLegacy(e)
		if b.Namespace != l.Namespace || b.Node != l.Node || b.Pod != l.Pod || b.Severity != l.Severity ||
			b.Module != l.Module || b.EventType != l.EventType || !b.Timestamp.Equal(l.Timestamp) {
			t.Fatalf("round trip changed a field:\n in: %+v\nout: %+v", l, b)
		}
		if len(b.Labels) != len(l.Labels) {
			t.Fatalf("labels: in %v out %v", l.Labels, b.Labels)
		}
		for k, v := range l.Labels {
			if b.Labels[k] != v {
				t.Fatalf("label %q: in %q out %q", k, v, b.Labels[k])
			}
		}
		if l.EventID != "" && b.EventID != l.EventID {
			t.Fatalf("event id: in %q out %q", l.EventID, b.EventID)
		}
		if l.EventID == "" && b.EventID != e.ID {
			t.Fatalf("generated id lost: %q vs %q", b.EventID, e.ID)
		}
		if string(b.Payload) != string(l.Payload) {
			t.Fatalf("payload: in %q out %q", l.Payload, b.Payload)
		}
	})
}

// Exact bytes of the CloudEvents body for a fixed event. If you change the neutral schema on
// purpose, update this constant together with docs/export-sinks.md.
func TestCloudEventsGoldenBody(t *testing.T) {
	e, err := FromLegacy(fixedLegacy(), LegacyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	got, err := FormatCloudEvent(e)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"specversion":"1.0","id":"5f0c1e2a-7b3d-4c8e-9a1f-0d2b4c6e8f10","source":"/titanops/earthworm",` +
		`"type":"io.titanops.event.v1","time":"2026-12-08T10:30:00.123Z","subject":"pod/production/agent-abc123",` +
		`"datacontenttype":"application/json","data":{"schema_version":1,"event_type":"earthworm.node_anomaly_detected",` +
		`"severity":"high","source":{"module":"earthworm"},"trust_level":"internal",` +
		`"subject":{"namespace":"production","node":"worker-1","pod":"agent-abc123"},` +
		`"evidence":[{"kind":"legacy_payload","summary":"{\"score\":0.95}","attributes":{"payload_bytes":"14","payload_truncated":"false"}}],` +
		`"labels":{"cluster":"prod-us-east","team":"sre"}},"severity":"high","trustlevel":"internal","namespace":"production"}`
	if string(got) != want {
		t.Fatalf("CloudEvents body changed:\n got: %s\nwant: %s", got, want)
	}
	parsed, err := events.ParseCloudEvent(got)
	if err != nil || parsed.ID != e.ID {
		t.Fatalf("the body does not parse back: %v", err)
	}
}

// Exact bytes of the legacy generic JSON format (webhook Format "json").
func TestLegacyJSONFormatGoldenBody(t *testing.T) {
	e, err := FromLegacy(fixedLegacy(), LegacyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	got, err := FormatWebhook(e)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"event_id":"5f0c1e2a-7b3d-4c8e-9a1f-0d2b4c6e8f10","timestamp":"2026-12-08T10:30:00.123Z",` +
		`"namespace":"production","severity":"high","module":"earthworm","event_type":"node_anomaly_detected",` +
		`"node":"worker-1","pod":"agent-abc123","payload":"{\"score\":0.95}","labels":{"cluster":"prod-us-east","team":"sre"}}`
	if string(got) != want {
		t.Fatalf("legacy JSON body changed:\n got: %s\nwant: %s", got, want)
	}
}

func TestCloudEventsRefusesInvalidEvent(t *testing.T) {
	e, _ := FromLegacy(fixedLegacy(), LegacyOptions{})
	e.Source.Module = "rogue"
	if _, err := FormatCloudEvent(e); err == nil {
		t.Fatal("an event outside the module registry must not be formatted")
	}
	e.Source.Module = "earthworm"
	e.ID = ""
	if _, err := FormatCloudEvent(e); !errors.Is(err, ErrMissingEventID) {
		t.Fatalf("want ErrMissingEventID, got %v", err)
	}
}

func ollinaiRisk(payload string) Event {
	return Event{
		Namespace: "production", Timestamp: time.Date(2026, 12, 8, 10, 30, 0, 0, time.UTC),
		Severity: "high", Module: "ollinai", EventType: "deployment_risk",
		Payload: []byte(payload), Node: "worker-1", Pod: "agent-abc123", EventID: idV4,
	}
}

func deploymentAttrsOf(ev events.Event) map[string]string {
	for _, e := range ev.Evidence {
		if e.Kind == "deployment" {
			return e.Attributes
		}
	}
	return nil
}

func TestFromLegacyOllinAIDeploymentEvidence(t *testing.T) {
	out, err := FromLegacy(ollinaiRisk(`{"service":"checkout","commit_sha":"abc123","deployer":"ana","risk_score":85}`), LegacyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	a := deploymentAttrsOf(out)
	if a["risk_score"] != "85" || a["service"] != "checkout" || a["commit_sha"] != "abc123" || a["deployer"] != "ana" {
		t.Fatalf("deployment attrs = %v", a)
	}
	if ToLegacy(out).Payload == nil {
		t.Fatal("legacy payload evidence lost")
	}
}

func TestFromLegacyOllinAIDeploymentEvidenceRejectsBadPayloads(t *testing.T) {
	for name, p := range map[string]string{
		"not json":     `{"risk_score":85`,
		"out of range": `{"risk_score":500}`,
		"negative":     `{"risk_score":-1}`,
		"missing":      `{"service":"x"}`,
	} {
		out, err := FromLegacy(ollinaiRisk(p), LegacyOptions{})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if deploymentAttrsOf(out) != nil {
			t.Fatalf("%s: deployment evidence must not be set", name)
		}
	}
	// Other modules and other event types never get the evidence.
	e := ollinaiRisk(`{"risk_score":85}`)
	e.EventType = "dora_metrics"
	if out, err := FromLegacy(e, LegacyOptions{}); err != nil || deploymentAttrsOf(out) != nil {
		t.Fatalf("dora_metrics: %v %v", err, deploymentAttrsOf(out))
	}
}
