package main

import (
	"context"
	"io"
	"log"
	"strings"
	"testing"
	"time"

	"github.com/mercadoalex/titanops/correlation"
	events "github.com/mercadoalex/titanops/shared/titanops-events"
	export "github.com/mercadoalex/titanops/shared/titanops-export"
	platform "github.com/mercadoalex/titanops/shared/titanops-platform"
)

// fakeModule is a platform.Module that keeps the kernel it was started with.
type fakeModule struct {
	id     string
	kernel platform.Kernel
}

func (m *fakeModule) ID() string      { return m.id }
func (m *fakeModule) Version() string { return "v0.0.0-test" }
func (m *fakeModule) Start(_ context.Context, k platform.Kernel) error {
	m.kernel = k
	return nil
}
func (m *fakeModule) Stop(context.Context) error { return nil }
func (m *fakeModule) HealthCheck(context.Context) platform.HealthStatus {
	return platform.HealthStatus{State: platform.HealthHealthy}
}

func newPipelineEngine(t *testing.T) *correlation.Engine {
	t.Helper()
	e, err := correlation.NewEngine(correlation.DefaultConfig(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func legacyEvent(module, eventType string) export.Event {
	return export.Event{
		Module:    module,
		EventType: eventType,
		Severity:  "high",
		Namespace: "prod",
		Node:      "node-1",
		Pod:       "pod-a",
		Timestamp: time.Now(),
	}
}

func TestKernelToEngineProducesIncident(t *testing.T) {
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
		t.Fatalf("emit a: %v", err)
	}
	// One module alone never makes an incident: an incident needs two distinct modules.
	if got, err := engine.Correlate(ctx); err != nil || len(got) != 0 {
		t.Fatalf("one module: %d incidents, err %v; want 0", len(got), err)
	}
	if err := b.kernel.Emit(ctx, legacyEvent("ebeecontrol", "policy_violation")); err != nil {
		t.Fatalf("emit b: %v", err)
	}
	got, err := engine.Correlate(ctx)
	if err != nil || len(got) != 1 {
		t.Fatalf("two modules: %d incidents, err %v; want 1", len(got), err)
	}
	inc := got[0]
	if len(inc.ModuleTrust) != 2 || inc.ModuleTrust["earthworm"] != events.TrustInternal || inc.ModuleTrust["ebeecontrol"] != events.TrustInternal {
		t.Fatalf("ModuleTrust = %v, want both modules internal", inc.ModuleTrust)
	}
	if again, _ := engine.Correlate(ctx); len(again) != 0 {
		t.Fatalf("second Correlate returned %d incidents, want 0", len(again))
	}
}

func TestPipelineEmitterRefusesUnauthenticated(t *testing.T) {
	engine := newPipelineEngine(t)
	p := &enginePipelineEmitter{engine: engine}
	ev := events.Event{
		SchemaVersion: events.SchemaVersion,
		ID:            events.NewUUIDv7(),
		Time:          time.Now().UTC(),
		Type:          "earthworm.heartbeat_missed",
		Severity:      events.SeverityHigh,
		Source:        events.Source{Module: "earthworm"},
		TrustLevel:    events.TrustUnauthenticated,
		Subject:       events.Subject{Node: "node-1"},
	}
	if err := p.Emit(context.Background(), ev); err == nil {
		t.Fatal("an unauthenticated event must be refused")
	}
	inc, _ := engine.ListIncidents(context.Background(), 0)
	if len(inc) != 0 {
		t.Fatal("no incident expected")
	}
}

func TestIngestWireEmptyIdentityNeverInternal(t *testing.T) {
	ctx := context.Background()
	engine := newPipelineEngine(t)
	for _, m := range []string{"earthworm", "ebeecontrol"} {
		ev := events.Event{
			SchemaVersion: events.SchemaVersion,
			ID:            events.NewUUIDv7(),
			Time:          time.Now().UTC(),
			Type:          m + ".x",
			Severity:      events.SeverityHigh,
			Source:        events.Source{Module: m},
			TrustLevel:    events.TrustInternal, // a forged claim
			Subject:       events.Subject{Node: "node-1", Pod: "pod-a", Namespace: "prod"},
		}
		if err := engine.IngestWire(ctx, ev, events.Identity{}); err != nil {
			t.Fatalf("IngestWire: %v", err)
		}
	}
	got, err := engine.Correlate(ctx)
	if err != nil || len(got) != 1 {
		t.Fatalf("Correlate: %d incidents, err %v; want 1", len(got), err)
	}
	for mod, tl := range got[0].ModuleTrust {
		if tl == events.TrustInternal {
			t.Fatalf("module %s stored as trust internal from an unauthenticated wire event", mod)
		}
	}
	if len(got[0].TrustedModules) != 0 {
		t.Fatalf("TrustedModules = %v, want none", got[0].TrustedModules)
	}
}

type failingBackend struct{}

func (failingBackend) Name() string { return "failing" }
func (failingBackend) Send(context.Context, events.Event) error {
	return io.ErrClosedPipe
}
func (failingBackend) IsEnabled() bool { return true }

func TestPipelineEmitterExportFailureDoesNotFailEmit(t *testing.T) {
	var sink strings.Builder
	log.SetOutput(&sink)
	defer log.SetOutput(io.Discard)
	engine := newPipelineEngine(t)
	p := &enginePipelineEmitter{engine: engine, exporter: export.NewMultiExporter(failingBackend{})}
	kernel := platform.NewKernel("test")
	kernel.SetEmitter(p)
	if err := kernel.Emit(context.Background(), legacyEvent("earthworm", "x")); err != nil {
		t.Fatalf("export failure must not fail the emit: %v", err)
	}
	if strings.Contains(sink.String(), "heartbeat") || strings.Contains(sink.String(), "node-1") {
		t.Fatalf("log leaked event content: %s", sink.String())
	}
}

func TestParseCorrelationInterval(t *testing.T) {
	for in, want := range map[string]time.Duration{"": 5 * time.Second, "1s": time.Second, "30s": 30 * time.Second} {
		got, err := parseCorrelationInterval(in)
		if err != nil || got != want {
			t.Errorf("%q: got %v, %v; want %v", in, got, err, want)
		}
	}
	for _, in := range []string{"0s", "999ms", "-5s", "abc", "5"} {
		if _, err := parseCorrelationInterval(in); err == nil {
			t.Errorf("%q must be rejected", in)
		}
	}
}

func TestCorrelationLoopRunsAndStops(t *testing.T) {
	engine := newPipelineEngine(t)
	ctx, cancel := context.WithCancel(context.Background())
	for _, m := range []string{"earthworm", "ebeecontrol"} {
		ev := events.Event{
			SchemaVersion: events.SchemaVersion, ID: events.NewUUIDv7(), Time: time.Now().UTC(),
			Type: m + ".x", Severity: events.SeverityHigh, Source: events.Source{Module: m},
			TrustLevel: events.TrustInternal, Subject: events.Subject{Node: "n"},
		}
		if err := engine.Ingest(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}
	l := startCorrelationLoop(ctx, engine, 20*time.Millisecond)
	deadline := time.After(2 * time.Second)
	for {
		if inc, _ := engine.ListIncidents(ctx, 0); len(inc) == 1 {
			break
		}
		select {
		case <-deadline:
			t.Fatal("loop produced no incident")
		case <-time.After(10 * time.Millisecond):
		}
	}
	cancel()
	done := make(chan struct{})
	go func() { l.wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("loop did not stop")
	}
}
