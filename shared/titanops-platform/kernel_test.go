package platform

import (
	"context"
	"errors"
	"log"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	events "github.com/mercadoalex/titanops/shared/titanops-events"
	export "github.com/mercadoalex/titanops/shared/titanops-export"
)

// --- Mock Module ---

type mockModule struct {
	id          string
	version     string
	startErr    error
	stopErr     error
	health      HealthStatus
	startCalls  int32
	stopCalls   int32
	shouldPanic bool
}

func (m *mockModule) ID() string      { return m.id }
func (m *mockModule) Version() string { return m.version }

func (m *mockModule) Start(_ context.Context, _ Kernel) error {
	atomic.AddInt32(&m.startCalls, 1)
	if m.shouldPanic {
		panic("test panic")
	}
	return m.startErr
}

func (m *mockModule) Stop(_ context.Context) error {
	atomic.AddInt32(&m.stopCalls, 1)
	return m.stopErr
}

func (m *mockModule) HealthCheck(_ context.Context) HealthStatus {
	return m.health
}

// --- Mock Emitter ---

type mockEmitter struct {
	events []events.Event
}

func (e *mockEmitter) Emit(_ context.Context, event events.Event) error {
	e.events = append(e.events, event)
	return nil
}

const (
	evtID1   = "6f1c0b9e-2d3a-4b5c-8d7e-1a2b3c4d5e6f"
	evtSkip  = "6f1c0b9e-2d3a-4b5c-8d7e-1a2b3c4d5e70"
	evtMatch = "6f1c0b9e-2d3a-4b5c-8d7e-1a2b3c4d5e71"
)

func validEvent(module, id string) export.Event {
	return export.Event{
		Namespace: "default",
		Module:    module,
		EventType: "test_event",
		Severity:  "low",
		EventID:   id,
		Timestamp: time.Now(),
	}
}

// --- Tests ---

func TestKernel_RegisterAndStartModule(t *testing.T) {
	kernel := NewKernel("test-cluster")
	emitter := &mockEmitter{}
	kernel.SetEmitter(emitter)

	mod := &mockModule{
		id:      "test-module",
		version: "v1.0.0",
		health:  HealthStatus{State: HealthHealthy, Message: "ok", LastCheck: time.Now()},
	}

	if err := kernel.Register(mod); err != nil {
		t.Fatalf("register failed: %v", err)
	}

	errs := kernel.StartAll(context.Background())
	if len(errs) != 0 {
		t.Fatalf("start failed: %v", errs)
	}

	if atomic.LoadInt32(&mod.startCalls) != 1 {
		t.Fatal("module Start not called")
	}
}

func TestKernel_DuplicateRegisterFails(t *testing.T) {
	kernel := NewKernel("test-cluster")

	mod := &mockModule{id: "dup", version: "v1.0.0"}
	if err := kernel.Register(mod); err != nil {
		t.Fatalf("first register failed: %v", err)
	}

	if err := kernel.Register(mod); err == nil {
		t.Fatal("duplicate register should fail")
	}
}

func TestKernel_ModuleStartFailureDoesNotCrashPlatform(t *testing.T) {
	kernel := NewKernel("test-cluster")
	kernel.SetEmitter(&mockEmitter{})

	good := &mockModule{id: "good", version: "v1.0.0", health: HealthStatus{State: HealthHealthy}}
	bad := &mockModule{id: "bad", version: "v1.0.0", startErr: errors.New("broken")}

	kernel.Register(good)
	kernel.Register(bad)

	errs := kernel.StartAll(context.Background())

	// One error expected (from "bad"), but "good" should still start.
	if len(errs) != 1 {
		t.Fatalf("expected 1 error, got %d: %v", len(errs), errs)
	}

	if atomic.LoadInt32(&good.startCalls) != 1 {
		t.Fatal("good module should have started")
	}
}

func TestKernel_PanicRecoveryOnStart(t *testing.T) {
	kernel := NewKernel("test-cluster")
	kernel.SetEmitter(&mockEmitter{})

	panicker := &mockModule{id: "panicker", version: "v1.0.0", shouldPanic: true}
	healthy := &mockModule{id: "healthy", version: "v1.0.0", health: HealthStatus{State: HealthHealthy}}

	kernel.Register(panicker)
	kernel.Register(healthy)

	errs := kernel.StartAll(context.Background())

	// Panicker should produce an error, but healthy should start fine.
	if len(errs) != 1 {
		t.Fatalf("expected 1 error from panic, got %d: %v", len(errs), errs)
	}

	if atomic.LoadInt32(&healthy.startCalls) != 1 {
		t.Fatal("healthy module should have started despite panicker")
	}
}

func TestKernel_StopAll(t *testing.T) {
	kernel := NewKernel("test-cluster")
	kernel.SetEmitter(&mockEmitter{})

	mod := &mockModule{id: "stoppable", version: "v1.0.0", health: HealthStatus{State: HealthHealthy}}
	kernel.Register(mod)
	kernel.StartAll(context.Background())

	kernel.StopAll(context.Background())

	if atomic.LoadInt32(&mod.stopCalls) != 1 {
		t.Fatal("module Stop not called")
	}
}

func TestKernel_HealthCheckAll(t *testing.T) {
	kernel := NewKernel("test-cluster")
	kernel.SetEmitter(&mockEmitter{})

	mod1 := &mockModule{id: "mod1", version: "v1.0.0", health: HealthStatus{State: HealthHealthy, Message: "all good"}}
	mod2 := &mockModule{id: "mod2", version: "v1.0.0", health: HealthStatus{State: HealthDegraded, Message: "partial"}}

	kernel.Register(mod1)
	kernel.Register(mod2)
	kernel.StartAll(context.Background())

	results := kernel.HealthCheckAll(context.Background())

	if len(results) != 2 {
		t.Fatalf("expected 2 health results, got %d", len(results))
	}

	if results["mod1"].State != HealthHealthy {
		t.Fatalf("mod1 should be healthy, got %q", results["mod1"].State)
	}
	if results["mod2"].State != HealthDegraded {
		t.Fatalf("mod2 should be degraded, got %q", results["mod2"].State)
	}
}

func TestKernel_EmitRoutesToSubscribers(t *testing.T) {
	kernel := NewKernel("test-cluster")
	emitter := &mockEmitter{}
	kernel.SetEmitter(emitter)

	ch := make(chan events.Event, 10)
	kernel.Subscribe(EventFilter{Module: "ebeecontrol"}, func(_ context.Context, event events.Event) {
		ch <- event
	})

	event := export.Event{
		Namespace: "default",
		Module:    "ebeecontrol",
		EventType: "honeytoken_access",
		Severity:  "high",
		EventID:   evtID1,
		Timestamp: time.Now(),
	}

	err := kernel.Emit(context.Background(), event)
	if err != nil {
		t.Fatalf("emit failed: %v", err)
	}

	select {
	case received := <-ch:
		if received.ID != evtID1 {
			t.Fatalf("wrong event delivered: %s", received.ID)
		}
	case <-time.After(1 * time.Second):
		t.Fatal("timed out waiting for event")
	}

	// Emitter should also have received it.
	if len(emitter.events) != 1 {
		t.Fatalf("emitter should have 1 event, got %d", len(emitter.events))
	}
}

func TestKernel_SubscribeFiltersByModule(t *testing.T) {
	kernel := NewKernel("test-cluster")
	kernel.SetEmitter(&mockEmitter{})

	ch := make(chan events.Event, 10)
	kernel.Subscribe(EventFilter{Module: "earthworm"}, func(_ context.Context, event events.Event) {
		ch <- event
	})

	// Emit an ebeecontrol event — should NOT be delivered.
	kernel.Emit(context.Background(), validEvent("ebeecontrol", evtSkip))
	// Emit an earthworm event — should be delivered.
	kernel.Emit(context.Background(), validEvent("earthworm", evtMatch))

	select {
	case received := <-ch:
		if received.ID != evtMatch {
			t.Fatalf("wrong event passed filter: %s", received.ID)
		}
	case <-time.After(1 * time.Second):
		t.Fatal("timed out waiting for filtered event")
	}

	// Verify the skipped event didn't arrive.
	select {
	case extra := <-ch:
		t.Fatalf("unexpected extra event: %s", extra.ID)
	case <-time.After(100 * time.Millisecond):
		// Good — no extra events.
	}
}

func TestKernel_GetModuleReturnsNilForUnknown(t *testing.T) {
	kernel := NewKernel("test-cluster")

	if m := kernel.GetModule("nonexistent"); m != nil {
		t.Fatal("expected nil for unknown module")
	}
}

func TestKernel_GetModuleReturnsRunningModule(t *testing.T) {
	kernel := NewKernel("test-cluster")
	kernel.SetEmitter(&mockEmitter{})

	mod := &mockModule{id: "findme", version: "v1.0.0"}
	kernel.Register(mod)
	kernel.StartAll(context.Background())

	found := kernel.GetModule("findme")
	if found == nil {
		t.Fatal("expected to find running module")
	}
	if found.ID() != "findme" {
		t.Fatalf("wrong module returned: %s", found.ID())
	}
}

func TestKernel_ClusterID(t *testing.T) {
	kernel := NewKernel("my-cluster-42")
	if kernel.ClusterID() != "my-cluster-42" {
		t.Fatalf("expected 'my-cluster-42', got %q", kernel.ClusterID())
	}
}

// The kernel edge converts the legacy event, and drops (never forwards) one that fails.
func TestKernel_EmitDropsInvalidLegacyEvents(t *testing.T) {
	cases := map[string]func(*export.Event){
		"module outside registry": func(e *export.Event) { e.Module = "rogue" },
		"bad severity":            func(e *export.Event) { e.Severity = "extreme" },
		"secret payload":          func(e *export.Event) { e.Payload = []byte("password=hunter2hunter2") },
		"no subject":              func(e *export.Event) { e.Namespace = "" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			var logs strings.Builder
			kernel := NewKernel("test-cluster")
			kernel.logger = log.New(&logs, "", 0)
			emitter := &mockEmitter{}
			kernel.SetEmitter(emitter)
			delivered := make(chan events.Event, 1)
			kernel.Subscribe(EventFilter{}, func(_ context.Context, e events.Event) { delivered <- e })

			ev := validEvent("earthworm", evtMatch)
			ev.Payload = []byte(`{"ok":true}`)
			mutate(&ev)
			if err := kernel.Emit(context.Background(), ev); err == nil {
				t.Fatal("an invalid event must be reported as an error")
			}
			if len(emitter.events) != 0 {
				t.Fatalf("an invalid event reached the emitter: %+v", emitter.events)
			}
			select {
			case <-delivered:
				t.Fatal("an invalid event reached a subscriber")
			case <-time.After(50 * time.Millisecond):
			}
			if strings.Contains(logs.String(), "hunter2") || strings.Contains(logs.String(), "rogue") {
				t.Errorf("the log line carries event content: %q", logs.String())
			}
			if logs.Len() == 0 {
				t.Error("the drop must be logged")
			}
		})
	}
}

func TestKernel_EmitDeliversInternalDomainEvent(t *testing.T) {
	kernel := NewKernel("test-cluster")
	emitter := &mockEmitter{}
	kernel.SetEmitter(emitter)
	ev := validEvent("ollinai", evtID1)
	ev.Labels = map[string]string{"team": "sre"}
	if err := kernel.Emit(context.Background(), ev); err != nil {
		t.Fatal(err)
	}
	if len(emitter.events) != 1 {
		t.Fatalf("want 1 event, got %d", len(emitter.events))
	}
	got := emitter.events[0]
	if got.TrustLevel != events.TrustInternal || got.Type != "ollinai.test_event" || got.ID != evtID1 {
		t.Errorf("unexpected event: %+v", got)
	}
}

func TestMatchesFilter_SeverityAndType(t *testing.T) {
	ev := events.Event{Type: "earthworm.heartbeat_missed", Severity: events.SeverityMedium, Source: events.Source{Module: "earthworm"}}
	cases := []struct {
		name string
		f    EventFilter
		want bool
	}{
		{"empty", EventFilter{}, true},
		{"min equal", EventFilter{MinSeverity: "medium"}, true},
		{"min lower", EventFilter{MinSeverity: "low"}, true},
		{"min higher", EventFilter{MinSeverity: "high"}, false},
		{"min critical", EventFilter{MinSeverity: "critical"}, false},
		{"full type", EventFilter{EventType: "earthworm.heartbeat_missed"}, true},
		{"local type", EventFilter{EventType: "heartbeat_missed"}, true},
		{"other type", EventFilter{EventType: "other"}, false},
		{"other module", EventFilter{Module: "ollinai"}, false},
	}
	for _, c := range cases {
		if got := matchesFilter(ev, c.f); got != c.want {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
}
