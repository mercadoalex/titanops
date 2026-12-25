package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mercadoalex/titanops/correlation"
	"github.com/mercadoalex/titanops/gateway"
	"github.com/mercadoalex/titanops/gateway/storetest"
	events "github.com/mercadoalex/titanops/shared/titanops-events"
	platform "github.com/mercadoalex/titanops/shared/titanops-platform"
)

// fakeSource is an incidentSource with crafted incidents, newest last like the engine.
type fakeSource struct {
	incidents []correlation.CorrelatedIncident
	err       error
}

func (f fakeSource) ListIncidents(ctx context.Context, limit int) ([]correlation.CorrelatedIncident, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if f.err != nil {
		return nil, f.err
	}
	return append([]correlation.CorrelatedIncident(nil), f.incidents...), nil
}

// correlated turns a contract record back into the engine's type, so the adapter converts it.
func correlated(r gateway.IncidentRecord) correlation.CorrelatedIncident {
	c := correlation.CorrelatedIncident{
		IncidentID:        r.Incident.ID,
		ConfidenceScore:   r.Incident.Confidence,
		Narrative:         r.Incident.Narrative,
		MatchedAttributes: r.Extra.MatchedAttrs,
		DetectedAt:        r.Incident.Time,
		ActionExecuted:    r.Extra.ActionTaken,
		ModuleTrust:       map[string]events.TrustLevel{},
	}
	if r.Extra.ActionOutcome == "failed" {
		c.ActionError = "executor failed"
	}
	for _, m := range r.Incident.Modules {
		c.ModuleTrust[m] = events.TrustInternal
	}
	for i, id := range r.Incident.EventIDs {
		c.ContributingEvents = append(c.ContributingEvents, events.Event{
			ID: id, Severity: events.SeverityHigh, Source: events.Source{Module: r.Incident.Modules[i%len(r.Incident.Modules)]},
			Subject: r.Incident.Subject,
		})
	}
	return c
}

func TestEngineIncidentStoreContract(t *testing.T) {
	storetest.RunIncidentContract(t, func(t *testing.T, records []gateway.IncidentRecord) gateway.IncidentStore {
		src := fakeSource{}
		// Insert in an order no sort asks for, so the adapter must sort.
		for i := len(records) - 1; i >= 0; i-- {
			src.incidents = append(src.incidents, correlated(records[i]))
		}
		return newEngineIncidentStore(src, events.Options{})
	})
}

func TestEngineIncidentStoreSkipsInvalidAndCounts(t *testing.T) {
	good := correlated(storetest.Seed()[0])
	bad := correlated(storetest.Seed()[1])
	bad.ConfidenceScore = 140 // fails events.CheckIncident
	s := newEngineIncidentStore(fakeSource{incidents: []correlation.CorrelatedIncident{good, bad}}, events.Options{})
	p, err := s.ListIncidents(context.Background(), gateway.IncidentQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Items) != 1 || p.Items[0].Incident.ID != good.IncidentID {
		t.Fatalf("served %d items, want only the valid one", len(p.Items))
	}
	if s.Skipped() != 1 {
		t.Fatalf("Skipped = %d, want 1", s.Skipped())
	}
}

func TestEngineIncidentStoreReturnsSourceError(t *testing.T) {
	s := newEngineIncidentStore(fakeSource{err: errors.New("boom")}, events.Options{})
	if _, err := s.ListIncidents(context.Background(), gateway.IncidentQuery{}); err == nil {
		t.Fatal("source error must be returned")
	}
}

func TestIncidentExtraMapping(t *testing.T) {
	cases := []struct {
		name string
		in   correlation.CorrelatedIncident
		want gateway.IncidentExtra
	}{
		{"executed", correlation.CorrelatedIncident{ActionExecuted: true}, gateway.IncidentExtra{ActionTaken: true, ActionOutcome: "success"}},
		{"failed", correlation.CorrelatedIncident{ActionError: "x"}, gateway.IncidentExtra{ActionOutcome: "failed"}},
		{"none", correlation.CorrelatedIncident{}, gateway.IncidentExtra{}},
	}
	for _, c := range cases {
		got := incidentExtra(c.in)
		if got.ActionTaken != c.want.ActionTaken || got.ActionOutcome != c.want.ActionOutcome {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}

func bearer(id string) (gateway.TokenEntry, string) {
	token := "tok-" + id
	sum := sha256.Sum256([]byte(token))
	return gateway.TokenEntry{ID: id, Role: gateway.RoleViewer, SHA256: hex.EncodeToString(sum[:])}, token
}

func TestKernelEmitToV1Incidents(t *testing.T) {
	ctx := context.Background()
	engine := newPipelineEngine(t)
	kernel := platform.NewKernel("test")
	kernel.SetEmitter(&enginePipelineEmitter{engine: engine})
	a, b := &fakeModule{id: "earthworm"}, &fakeModule{id: "ebeecontrol"}
	for _, m := range []platform.Module{a, b} {
		if err := kernel.Register(m); err != nil {
			t.Fatal(err)
		}
	}
	if errs := kernel.StartAll(ctx); len(errs) > 0 {
		t.Fatalf("StartAll: %v", errs)
	}
	defer kernel.StopAll(ctx)
	if err := a.kernel.Emit(ctx, legacyEvent("earthworm", "heartbeat_missed")); err != nil {
		t.Fatal(err)
	}
	if err := b.kernel.Emit(ctx, legacyEvent("ebeecontrol", "policy_violation")); err != nil {
		t.Fatal(err)
	}
	if got, err := engine.Correlate(ctx); err != nil || len(got) != 1 {
		t.Fatalf("Correlate: %d, %v", len(got), err)
	}

	entry, token := bearer("viewer-vic")
	auth, err := gateway.NewAuthenticator([]gateway.TokenEntry{entry})
	if err != nil {
		t.Fatal(err)
	}
	gw := gateway.NewGateway()
	gw.SetAuthenticator(auth)
	if !gw.SetCursorKey([]byte("0123456789abcdef0123456789abcdef")) {
		t.Fatal("cursor key rejected")
	}
	gw.SetIncidentStore(newEngineIncidentStore(engine, events.Options{}))
	mux := http.NewServeMux()
	gw.RegisterRoutes(mux)

	get := func(auth string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/v1/incidents", nil)
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	rec := get("Bearer " + token)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Items []struct {
			ID         string   `json:"id"`
			Modules    []string `json:"modules"`
			Confidence int      `json:"confidence"`
		} `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Items) != 1 {
		t.Fatalf("got %d incidents, want 1: %s", len(body.Items), rec.Body.String())
	}
	it := body.Items[0]
	if strings.Join(it.Modules, ",") != "earthworm,ebeecontrol" || it.Confidence <= 0 || it.ID == "" {
		t.Fatalf("incident = %+v", it)
	}
	// The same incident through the filter the dashboard uses.
	req := httptest.NewRequest(http.MethodGet, "/v1/incidents?module=earthworm&min_confidence=1&sort=confidence", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec2 := httptest.NewRecorder()
	mux.ServeHTTP(rec2, req)
	if rec2.Code != http.StatusOK || !strings.Contains(rec2.Body.String(), it.ID) {
		t.Fatalf("filtered: %d %s", rec2.Code, rec2.Body.String())
	}

	if rec := get(""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no token: status %d, want 401", rec.Code)
	}
	if rec := get("Bearer wrong-token"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad token: status %d, want 401", rec.Code)
	}

	// Scope enforcement is live on the same mux: a viewer lacks the write scope. No role
	// lacks incidents:read today, so a 403 on this route cannot be produced.
	wreq := httptest.NewRequest(http.MethodPost, "/v1/actions/x/approve", strings.NewReader("{}"))
	wreq.Header.Set("Authorization", "Bearer "+token)
	wrec := httptest.NewRecorder()
	mux.ServeHTTP(wrec, wreq)
	if wrec.Code != http.StatusForbidden {
		t.Fatalf("viewer write: status %d, want 403: %s", wrec.Code, wrec.Body.String())
	}
}
