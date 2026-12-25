package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mercadoalex/titanops/gateway"
	platform "github.com/mercadoalex/titanops/shared/titanops-platform"
)

// stateModule is a fakeModule with a settable health result and start error.
type stateModule struct {
	fakeModule
	health   platform.HealthStatus
	startErr error
}

func (m *stateModule) Start(ctx context.Context, k platform.Kernel) error {
	if m.startErr != nil {
		return m.startErr
	}
	return m.fakeModule.Start(ctx, k)
}

func (m *stateModule) HealthCheck(context.Context) platform.HealthStatus { return m.health }

type fakeStatuses []platform.ModuleStatus

func (f fakeStatuses) ModuleStatuses(context.Context) []platform.ModuleStatus { return f }

func TestKernelHealthSourceMapping(t *testing.T) {
	at := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	fixed := func() time.Time { return at }
	src := &kernelHealthSource{now: fixed, src: fakeStatuses{
		{ID: "a", State: platform.ModuleRunning, Health: &platform.HealthStatus{State: platform.HealthHealthy, LastCheck: at.Add(-time.Minute)}},
		{ID: "b", State: platform.ModuleRunning, Health: &platform.HealthStatus{State: platform.HealthDegraded, Message: "slow"}},
		{ID: "c", State: platform.ModuleRunning, Health: &platform.HealthStatus{State: "surprise"}},
		{ID: "d", State: platform.ModuleStopped},
		{ID: "e", State: platform.ModuleFailed},
		{ID: "f", State: platform.ModuleRegistered},
		// A running module without a health result must not be reported healthy.
		{ID: "g", State: platform.ModuleRunning},
	}}
	recs, err := src.ListModuleHealth(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][2]string{
		"a": {"healthy", ""}, "b": {"degraded", "slow"}, "c": {"unhealthy", ""},
		"d": {"unhealthy", "module state: stopped"}, "e": {"unhealthy", "module state: failed"},
		"f": {"unhealthy", "module state: registered"}, "g": {"unhealthy", "module state: running"},
	}
	if len(recs) != len(want) {
		t.Fatalf("%d records, want %d", len(recs), len(want))
	}
	for _, r := range recs {
		w := want[r.Module]
		if r.State != w[0] || r.Message != w[1] {
			t.Errorf("%s: %q %q, want %q %q", r.Module, r.State, r.Message, w[0], w[1])
		}
	}
	if !recs[0].LastCheck.Equal(at.Add(-time.Minute)) || !recs[1].LastCheck.Equal(at) {
		t.Errorf("LastCheck: %v %v", recs[0].LastCheck, recs[1].LastCheck)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := src.ListModuleHealth(ctx); err == nil {
		t.Error("a cancelled context must return an error")
	}
}

func TestKernelToV1ModuleHealth(t *testing.T) {
	ctx := context.Background()
	kernel := platform.NewKernel("test")
	kernel.SetEmitter(&enginePipelineEmitter{engine: newPipelineEngine(t)})
	good := &stateModule{fakeModule: fakeModule{id: "earthworm"}, health: platform.HealthStatus{State: platform.HealthHealthy}}
	slow := &stateModule{fakeModule: fakeModule{id: "quack"}, health: platform.HealthStatus{State: platform.HealthDegraded, Message: "queue deep"}}
	broken := &stateModule{fakeModule: fakeModule{id: "tlapix"}, startErr: errors.New("no cluster")}
	for _, m := range []platform.Module{good, slow, broken} {
		if err := kernel.Register(m); err != nil {
			t.Fatal(err)
		}
	}
	if errs := kernel.StartAll(ctx); len(errs) != 1 {
		t.Fatalf("StartAll errors: %v", errs)
	}

	entry, token := bearer("viewer-vic")
	auth, err := gateway.NewAuthenticator([]gateway.TokenEntry{entry})
	if err != nil {
		t.Fatal(err)
	}
	gw := gateway.NewGateway()
	gw.SetAuthenticator(auth)
	src := newKernelHealthSource(kernel)
	gw.SetModuleHealthSource(src)
	mux := http.NewServeMux()
	gw.RegisterRoutes(mux)
	mux.Handle("/api/modules/health", gw.Protect(gateway.RoleViewer, legacyModulesHealthHandler(src)))

	get := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	states := func() map[string]string {
		rec := get("/v1/modules/health")
		if rec.Code != http.StatusOK {
			t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
		}
		var body struct {
			Items []struct{ Module, State, Message string }
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, it := range body.Items {
			out[it.Module] = it.State
		}
		return out
	}

	got := states()
	want := map[string]string{"earthworm": "healthy", "quack": "degraded", "tlapix": "unhealthy"}
	if len(got) != 3 || got["earthworm"] != want["earthworm"] || got["quack"] != want["quack"] || got["tlapix"] != want["tlapix"] {
		t.Fatalf("running: %v, want %v", got, want)
	}

	// Stop the modules: the same call must now show every module as not healthy.
	kernel.StopAll(ctx)
	got = states()
	for _, m := range []string{"earthworm", "quack", "tlapix"} {
		if got[m] != "unhealthy" {
			t.Errorf("after StopAll %s = %q, want unhealthy", m, got[m])
		}
	}
	if body := get("/v1/modules/health").Body.String(); !strings.Contains(body, "module state: stopped") {
		t.Errorf("stopped reason missing: %s", body)
	}

	// The two legacy routes read the same source.
	var legacy []gateway.ModuleHealth
	rec := get("/api/health")
	if err := json.Unmarshal(rec.Body.Bytes(), &legacy); err != nil || len(legacy) != 3 {
		t.Fatalf("/api/health: %d %v %s", rec.Code, err, rec.Body.String())
	}
	for _, m := range legacy {
		if m.Status != "unavailable" {
			t.Errorf("/api/health %s = %q", m.Module, m.Status)
		}
	}
	var keyed map[string]struct{ State string }
	rec = get("/api/modules/health")
	if err := json.Unmarshal(rec.Body.Bytes(), &keyed); err != nil || len(keyed) != 3 || keyed["earthworm"].State != "unhealthy" {
		t.Fatalf("/api/modules/health: %d %v %s", rec.Code, err, rec.Body.String())
	}
}
