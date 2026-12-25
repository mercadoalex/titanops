package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeHealthSource is a ModuleHealthSource with crafted records.
type fakeHealthSource struct {
	mu      sync.Mutex
	records []ModuleHealthRecord
	err     error
}

func (f *fakeHealthSource) ListModuleHealth(context.Context) ([]ModuleHealthRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	return append([]ModuleHealthRecord(nil), f.records...), nil
}

func (f *fakeHealthSource) set(r []ModuleHealthRecord) {
	f.mu.Lock()
	f.records = r
	f.mu.Unlock()
}

// oneModuleHealth is a minimal source for tests that need a 200 from a health route
// to exercise authentication, rate limits or TLS.
func oneModuleHealth() *fakeHealthSource {
	return &fakeHealthSource{records: []ModuleHealthRecord{{Module: "earthworm", State: HealthStateHealthy, LastCheck: time.Now()}}}
}

func TestModuleHealthReflectsTheSource(t *testing.T) {
	gw, mux := setupTestGateway(t)
	at := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	src := &fakeHealthSource{records: []ModuleHealthRecord{
		{Module: "earthworm", State: HealthStateHealthy, LastCheck: at},
		{Module: "quack", State: HealthStateDegraded, Message: "slow", LastCheck: at},
		{Module: "tlapix", State: HealthStateUnhealthy, Message: "module state: stopped", LastCheck: at},
	}}
	gw.SetModuleHealthSource(src)

	var v1 struct {
		Items []struct {
			Module, State, Message string
		}
	}
	rec := send(mux, "GET", "/v1/modules/health", "viewer-vic", "", nil)
	if rec.Code != 200 {
		t.Fatalf("v1: %d %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &v1); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, it := range v1.Items {
		got[it.Module] = it.State
	}
	want := map[string]string{"earthworm": "healthy", "quack": "degraded", "tlapix": "unhealthy"}
	if len(got) != 3 || got["earthworm"] != want["earthworm"] || got["quack"] != want["quack"] || got["tlapix"] != want["tlapix"] {
		t.Fatalf("v1 states = %v, want %v", got, want)
	}

	// The legacy route reads the same source and keeps its own words.
	rec = send(mux, "GET", "/api/health", "viewer-vic", "", nil)
	if rec.Code != 200 {
		t.Fatalf("legacy: %d", rec.Code)
	}
	var legacy []ModuleHealth
	if err := json.Unmarshal(rec.Body.Bytes(), &legacy); err != nil {
		t.Fatal(err)
	}
	lw := map[string]string{}
	for _, m := range legacy {
		lw[m.Module] = m.Status
	}
	if lw["earthworm"] != "operational" || lw["quack"] != "degraded" || lw["tlapix"] != "unavailable" {
		t.Fatalf("legacy statuses = %v", lw)
	}

	// A change in the source shows on the next call: nothing is cached or seeded.
	src.set(nil)
	rec = send(mux, "GET", "/v1/modules/health", "viewer-vic", "", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"items":[]`) {
		t.Fatalf("empty source: %d %s", rec.Code, rec.Body.String())
	}
}

func TestModuleHealthWithoutASourceIsNotReady(t *testing.T) {
	_, mux := setupTestGateway(t)
	sp, _ := loadSpec()
	checkProblem(t, sp, "no source", send(mux, "GET", "/v1/modules/health", "viewer-vic", "", nil), 503, CodeNotReady)
	if rec := send(mux, "GET", "/api/health", "viewer-vic", "", nil); rec.Code != 503 {
		t.Fatalf("legacy without source: %d, want 503", rec.Code)
	}
}

func TestModuleHealthSourceErrorIsNotReadyAndLeaksNothing(t *testing.T) {
	gw, mux := setupTestGateway(t)
	gw.SetModuleHealthSource(&fakeHealthSource{err: errors.New("secret-internal-detail")})
	sp, _ := loadSpec()
	rec := send(mux, "GET", "/v1/modules/health", "viewer-vic", "", nil)
	checkProblem(t, sp, "source error", rec, 503, CodeNotReady)
	if strings.Contains(rec.Body.String(), "secret-internal-detail") {
		t.Fatal("source error text reached the response")
	}
	rec = send(mux, "GET", "/api/health", "viewer-vic", "", nil)
	if rec.Code != 503 || strings.Contains(rec.Body.String(), "secret-internal-detail") {
		t.Fatalf("legacy: %d %s", rec.Code, rec.Body.String())
	}
}

func TestModuleHealthMessageIsBounded(t *testing.T) {
	gw, mux := setupTestGateway(t)
	gw.SetModuleHealthSource(&fakeHealthSource{records: []ModuleHealthRecord{
		{Module: "quack", State: HealthStateDegraded, Message: strings.Repeat("é", 2000), LastCheck: time.Now()},
	}})
	rec := send(mux, "GET", "/v1/modules/health", "viewer-vic", "", nil)
	var body struct{ Items []struct{ Message string } }
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || len(body.Items) != 1 {
		t.Fatalf("%v %s", err, rec.Body.String())
	}
	if n := len([]rune(body.Items[0].Message)); n != maxHealthMessage {
		t.Fatalf("message has %d runes, want %d", n, maxHealthMessage)
	}
}
