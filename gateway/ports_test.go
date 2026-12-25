package gateway

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

type fakeIncidentStore struct {
	page IncidentPage
	err  error
	last IncidentQuery
}

func (f *fakeIncidentStore) ListIncidents(_ context.Context, q IncidentQuery) (IncidentPage, error) {
	f.last = q
	return f.page, f.err
}

func fakeGateway(t *testing.T, f *fakeIncidentStore) *http.ServeMux {
	t.Helper()
	gw, _ := seededGateway(t)
	gw.SetIncidentStore(f)
	mux := http.NewServeMux()
	gw.RegisterRoutes(mux)
	return mux
}

func TestV1IncidentsStoreErrorIsAProblemWithoutInternals(t *testing.T) {
	f := &fakeIncidentStore{err: errors.New("dial tcp 10.1.2.3:5432: password=hunter2 refused")}
	mux := fakeGateway(t, f)
	rec := send(mux, "GET", "/v1/incidents", "viewer-vic", "", nil)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d, body %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/problem+json") {
		t.Errorf("content type %q", ct)
	}
	for _, leak := range []string{"hunter2", "10.1.2.3", "5432"} {
		if strings.Contains(rec.Body.String(), leak) {
			t.Errorf("response leaks %q: %s", leak, rec.Body.String())
		}
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Error("missing Retry-After")
	}

	rec = send(mux, "GET", "/api/correlations", "viewer-vic", "", nil)
	if rec.Code != http.StatusServiceUnavailable || strings.Contains(rec.Body.String(), "hunter2") {
		t.Fatalf("legacy: status %d, body %s", rec.Code, rec.Body.String())
	}
}

func TestV1IncidentsPassesTheQueryAndKeepsTheStoreOrder(t *testing.T) {
	in, extra := goldenIncident()
	second := in
	second.ID = "0190a1b2-c3d4-7e5f-8a6b-7c8d9e0f1a2d"
	second.Time = in.Time.Add(time.Hour)
	// The fake returns an order no sort would produce. The handler must not reorder it.
	f := &fakeIncidentStore{page: IncidentPage{Items: []IncidentRecord{{Incident: in, Extra: extra}, {Incident: second, Extra: extra}}}}
	mux := fakeGateway(t, f)
	rec := send(mux, "GET", "/v1/incidents?sort=confidence&min_confidence=40&module=earthworm&detected_after=2029-01-01T00:00:00Z", "viewer-vic", "", nil)
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if f.last.Sort != SortConfidenceAsc || f.last.MinConfidence != 40 || len(f.last.Modules) != 1 || f.last.Modules[0] != "earthworm" || f.last.After.IsZero() {
		t.Fatalf("query = %+v", f.last)
	}
	body := rec.Body.String()
	if strings.Index(body, in.ID) > strings.Index(body, second.ID) || !strings.Contains(body, second.ID) {
		t.Fatalf("store order not kept: %s", body)
	}
}

func TestSetIncidentStoreIgnoresNil(t *testing.T) {
	gw := NewGateway()
	gw.SetIncidentStore(nil)
	if gw.incidents == nil {
		t.Fatal("nil store replaced the default")
	}
}

func TestIncidentQueryNormalization(t *testing.T) {
	q := IncidentQuery{Limit: MaxIncidentQueryLimit + 1}.normalized()
	if q.Limit != MaxIncidentQueryLimit || q.Sort != SortDetectedAtDesc {
		t.Fatalf("normalized = %+v", q)
	}
	if q := (IncidentQuery{Limit: -1, Sort: "bogus"}).normalized(); q.Limit != MaxIncidentQueryLimit || q.Sort != SortDetectedAtDesc {
		t.Fatalf("normalized = %+v", q)
	}
}
