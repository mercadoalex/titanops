package gateway

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"context"

	events "github.com/mercadoalex/titanops/shared/titanops-events"
	"pgregory.net/rapid"
)

var reV7 = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

var fixedNow = time.Date(2030, 1, 2, 3, 4, 10, 0, time.UTC)

func goldenIncident() (events.Incident, IncidentExtra) {
	return events.Incident{
			ID:         "0190a1b2-c3d4-7e5f-8a6b-7c8d9e0f1a2b",
			Time:       time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC),
			Severity:   events.SeverityHigh,
			Subject:    events.Subject{Node: "node-1"},
			Confidence: 85,
			Narrative:  "Node anomaly correlated with a risky deployment",
			Modules:    []string{"earthworm", "ollinai"},
			EventIDs:   []string{"0190a1b2-c3d4-4e5f-8a6b-7c8d9e0f1a2c"},
		}, IncidentExtra{
			MatchedAttrs: []string{"node", "service"}, ActionTaken: true, ActionOutcome: "success",
		}
}

// The REST JSON of GET /api/correlations must not change with the domain type.
// The golden file holds the bytes the pre-migration CorrelatedIncident encoder wrote
// for the same values (same keys, same value types, same order).
func TestCorrelationsJSONGolden(t *testing.T) {
	in, extra := goldenIncident()
	store := NewCorrelationStore()
	store.SetOptions(events.Options{Now: fixedNow})
	if err := store.AddIncident(context.Background(), in, extra); err != nil {
		t.Fatal(err)
	}
	got := store.Since(context.Background(), time.Time{})
	b, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile("testdata/correlations.golden.json")
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(want)) != string(b) {
		t.Fatalf("REST shape changed\nwant %s\n got %s", want, b)
	}
}

func TestCorrelationsEndpointShape(t *testing.T) {
	gw, mux := setupTestGateway(t)
	in, extra := goldenIncident()
	in.Time = time.Now().UTC().Add(-time.Minute)
	if err := gw.Correlations().AddIncident(context.Background(), in, extra); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/correlations", nil)
	authAs(req, "viewer-vic")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	var raw []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil || len(raw) != 1 {
		t.Fatalf("decode: %v %s", err, rec.Body.String())
	}
	keys := []string{"incident_id", "modules", "confidence", "narrative", "matched_attributes", "detected_at", "action_taken", "action_outcome"}
	if len(raw[0]) != len(keys) {
		t.Fatalf("unexpected keys: %v", raw[0])
	}
	for _, k := range keys {
		if _, ok := raw[0][k]; !ok {
			t.Errorf("missing key %s", k)
		}
	}
	if c, ok := raw[0]["confidence"].(float64); !ok || c != 85 {
		t.Errorf("confidence = %v", raw[0]["confidence"])
	}
}

func TestPropertyFromIncidentRange(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		in, extra := goldenIncident()
		in.ID = events.NewUUIDv7()
		in.Confidence = rapid.IntRange(0, 100).Draw(t, "confidence")
		if err := events.CheckIncident(in, events.Options{Now: fixedNow}); err != nil {
			t.Fatalf("valid incident rejected: %v", err)
		}
		out := FromIncident(in, extra)
		if out.Confidence < 0 || out.Confidence > 100 {
			t.Fatalf("confidence %d out of range", out.Confidence)
		}
		if !reV7.MatchString(out.IncidentID) {
			t.Fatalf("incident id %q is not a UUID v7", out.IncidentID)
		}
	})
}

func TestStoreRejectsInvalidIncident(t *testing.T) {
	cases := map[string]func(*events.Incident){
		"confidence above 100": func(i *events.Incident) { i.Confidence = 101 },
		"negative confidence":  func(i *events.Incident) { i.Confidence = -1 },
		"v4 id":                func(i *events.Incident) { i.ID = "0190a1b2-c3d4-4e5f-8a6b-7c8d9e0f1a2b" },
		"legacy id":            func(i *events.Incident) { i.ID = "inc-1" },
		"no linked events":     func(i *events.Incident) { i.EventIDs = nil },
	}
	for name, mut := range cases {
		t.Run(name, func(t *testing.T) {
			in, extra := goldenIncident()
			mut(&in)
			store := NewCorrelationStore()
			store.SetOptions(events.Options{Now: fixedNow})
			if err := store.AddIncident(context.Background(), in, extra); err == nil {
				t.Fatal("expected rejection")
			}
			if got := store.Since(context.Background(), time.Time{}); len(got) != 0 {
				t.Fatalf("rejected incident is served: %+v", got)
			}
		})
	}
}
