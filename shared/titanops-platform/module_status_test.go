package platform

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	events "github.com/mercadoalex/titanops/shared/titanops-events"
)

// discardEmitter is safe for concurrent use, unlike mockEmitter.
type discardEmitter struct{}

func (discardEmitter) Emit(context.Context, events.Event) error { return nil }

type panicHealthModule struct{ mockModule }

func (m *panicHealthModule) HealthCheck(context.Context) HealthStatus { panic("health boom") }

func statusByID(t *testing.T, k *RuntimeKernel) map[string]ModuleStatus {
	t.Helper()
	out := map[string]ModuleStatus{}
	for _, s := range k.ModuleStatuses(context.Background()) {
		out[s.ID] = s
	}
	return out
}

func TestModuleStatuses_LifecycleStates(t *testing.T) {
	ctx := context.Background()
	k := NewKernel("c")
	k.SetEmitter(&mockEmitter{})
	ok := &mockModule{id: "ok", version: "v1", health: HealthStatus{State: HealthDegraded, Message: "slow"}}
	bad := &mockModule{id: "bad", version: "v2", startErr: errors.New("nope")}
	idle := &mockModule{id: "idle", version: "v3"}
	for _, m := range []Module{ok, bad, idle} {
		if err := k.Register(m); err != nil {
			t.Fatal(err)
		}
	}
	got := statusByID(t, k)
	if got["ok"].State != ModuleRegistered || got["ok"].Health != nil {
		t.Fatalf("before start: %+v", got["ok"])
	}

	// Start only ok and bad: startModule is the per-module path StartAll uses.
	_ = k.startModule(ctx, "ok")
	_ = k.startModule(ctx, "bad")
	got = statusByID(t, k)
	if s := got["ok"]; s.State != ModuleRunning || s.Version != "v1" || s.Health == nil || s.Health.State != HealthDegraded {
		t.Fatalf("running: %+v", s)
	}
	if s := got["bad"]; s.State != ModuleFailed || s.Health != nil {
		t.Fatalf("failed: %+v", s)
	}
	if s := got["idle"]; s.State != ModuleRegistered || s.Health != nil {
		t.Fatalf("registered: %+v", s)
	}

	k.StopAll(ctx)
	if s := statusByID(t, k)["ok"]; s.State != ModuleStopped || s.Health != nil {
		t.Fatalf("stopped: %+v", s)
	}
}

func TestModuleStatuses_StoppedAndFailedDoNotCallHealthCheck(t *testing.T) {
	ctx := context.Background()
	k := NewKernel("c")
	p := &panicHealthModule{mockModule{id: "p", version: "v"}}
	if err := k.Register(p); err != nil {
		t.Fatal(err)
	}
	k.StartAll(ctx)
	k.StopAll(ctx)
	// A panicking HealthCheck would be reported unhealthy if it were called.
	if s := statusByID(t, k)["p"]; s.Health != nil || s.State != ModuleStopped {
		t.Fatalf("%+v", s)
	}
}

func TestModuleStatuses_PanicInHealthCheckIsUnhealthy(t *testing.T) {
	ctx := context.Background()
	k := NewKernel("c")
	p := &panicHealthModule{mockModule{id: "p", version: "v"}}
	if err := k.Register(p); err != nil {
		t.Fatal(err)
	}
	k.StartAll(ctx)
	s := statusByID(t, k)["p"]
	if s.State != ModuleRunning || s.Health == nil || s.Health.State != HealthUnhealthy {
		t.Fatalf("%+v", s)
	}
}

func TestModuleStatuses_LastEventTime(t *testing.T) {
	ctx := context.Background()
	k := NewKernel("c")
	k.SetEmitter(&mockEmitter{})
	m := &mockModule{id: "earthworm", version: "v"}
	if err := k.Register(m); err != nil {
		t.Fatal(err)
	}
	k.StartAll(ctx)
	if s := statusByID(t, k)["earthworm"]; !s.LastEvent.IsZero() {
		t.Fatalf("LastEvent before any event: %v", s.LastEvent)
	}
	before := time.Now().UTC().Add(-time.Second)
	if err := k.Emit(ctx, validEvent("earthworm", evtID1)); err != nil {
		t.Fatal(err)
	}
	first := statusByID(t, k)["earthworm"].LastEvent
	if first.Before(before) {
		t.Fatalf("LastEvent %v not updated", first)
	}
	time.Sleep(2 * time.Millisecond)
	if err := k.Emit(ctx, validEvent("earthworm", evtSkip)); err != nil {
		t.Fatal(err)
	}
	if second := statusByID(t, k)["earthworm"].LastEvent; !second.After(first) {
		t.Fatalf("LastEvent did not advance: %v then %v", first, second)
	}
}

func TestModuleStatuses_LastEventBoundedToRegisteredModules(t *testing.T) {
	ctx := context.Background()
	k := NewKernel("c")
	k.SetEmitter(&mockEmitter{})
	if err := k.Register(&mockModule{id: "earthworm", version: "v"}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"tlapix", "quack", "ebeecontrol"} {
		_ = k.Emit(ctx, validEvent(name, evtID1))
	}
	k.mu.RLock()
	n := len(k.lastEvent)
	k.mu.RUnlock()
	if n != 0 {
		t.Fatalf("lastEvent holds %d entries for unregistered modules", n)
	}
	if got := k.ModuleStatuses(ctx); len(got) != 1 || got[0].ID != "earthworm" {
		t.Fatalf("statuses: %+v", got)
	}
}

func TestModuleStatuses_SortedAndRaceFree(t *testing.T) {
	ctx := context.Background()
	k := NewKernel("c")
	k.SetEmitter(discardEmitter{})
	for _, id := range []string{"tlapix", "earthworm", "quack"} {
		if err := k.Register(&mockModule{id: id, version: "v", health: HealthStatus{State: HealthHealthy}}); err != nil {
			t.Fatal(err)
		}
	}
	k.StartAll(ctx)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				_ = k.ModuleStatuses(ctx)
			}
		}()
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				_ = k.Emit(ctx, validEvent("earthworm", evtID1))
			}
		}(i)
	}
	wg.Wait()
	got := k.ModuleStatuses(ctx)
	if len(got) != 3 || got[0].ID != "earthworm" || got[1].ID != "quack" || got[2].ID != "tlapix" {
		t.Fatalf("order: %+v", got)
	}
}
