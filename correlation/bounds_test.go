package correlation

import (
	"context"
	"testing"
	"time"

	"pgregory.net/rapid"
)

func boundedEngine(t testing.TB, maxInc, maxEv int) *Engine {
	t.Helper()
	cfg := DefaultConfig()
	cfg.MaxIncidents = maxInc
	cfg.MaxWindowEvents = maxEv
	e, err := NewEngine(cfg, nil, nil)
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	return e
}

func TestCorrelate_IdempotentWithoutNewEvents(t *testing.T) {
	ctx := context.Background()
	e := boundedEngine(t, 0, 0)
	for _, m := range []string{"earthworm", "tlapix"} {
		if err := e.Ingest(ctx, makeEvent(m, "n1", "p1", "ns", "x", 0)); err != nil {
			t.Fatal(err)
		}
	}
	first, err := e.Correlate(ctx)
	if err != nil || len(first) != 1 {
		t.Fatalf("first Correlate = %d incidents, err %v; want 1", len(first), err)
	}
	second, err := e.Correlate(ctx)
	if err != nil || len(second) != 0 {
		t.Fatalf("second Correlate = %d incidents, err %v; want 0", len(second), err)
	}
	if all, _ := e.GetIncidents(ctx, IncidentFilter{}); len(all) != 1 {
		t.Fatalf("stored %d incidents, want 1", len(all))
	}
}

func TestCorrelate_NewEventProducesNewIncident(t *testing.T) {
	ctx := context.Background()
	e := boundedEngine(t, 0, 0)
	_ = e.Ingest(ctx, makeEvent("earthworm", "n1", "p1", "ns", "x", 0))
	_ = e.Ingest(ctx, makeEvent("tlapix", "n1", "p1", "ns", "x", 0))
	if got, _ := e.Correlate(ctx); len(got) != 1 {
		t.Fatalf("want 1 incident, got %d", len(got))
	}
	_ = e.Ingest(ctx, makeEvent("ebeecontrol", "n1", "p1", "ns", "y", 0))
	got, _ := e.Correlate(ctx)
	if len(got) != 1 {
		t.Fatalf("want 1 new incident after a new event, got %d", len(got))
	}
	if len(got[0].ContributingEvents) != 3 {
		t.Fatalf("new incident has %d events, want 3", len(got[0].ContributingEvents))
	}
	if again, _ := e.Correlate(ctx); len(again) != 0 {
		t.Fatalf("third Correlate returned %d incidents, want 0", len(again))
	}
}

func TestCorrelate_ReportedEntriesPrunedWithWindow(t *testing.T) {
	ctx := context.Background()
	e := boundedEngine(t, 0, 0)
	_ = e.Ingest(ctx, makeEvent("earthworm", "n1", "p1", "ns", "x", 0))
	_ = e.Ingest(ctx, makeEvent("tlapix", "n1", "p1", "ns", "x", 0))
	_, _ = e.Correlate(ctx)
	e.mu.Lock()
	for id := range e.reported {
		e.reported[id] = time.Now().Add(-2 * e.config.TimeWindow)
	}
	e.events = nil
	e.mu.Unlock()
	_, _ = e.Correlate(ctx)
	e.mu.RLock()
	n := len(e.reported)
	e.mu.RUnlock()
	if n != 0 {
		t.Fatalf("reported has %d entries after the window passed, want 0", n)
	}
}

func TestBounds_IncidentEviction(t *testing.T) {
	ctx := context.Background()
	e := boundedEngine(t, 2, 0)
	for i := 0; i < 5; i++ {
		node := "n" + string(rune('a'+i))
		_ = e.Ingest(ctx, makeEvent("earthworm", node, "", "", "x", 0))
		_ = e.Ingest(ctx, makeEvent("tlapix", node, "", "", "x", 0))
		if got, _ := e.Correlate(ctx); len(got) != 1 {
			t.Fatalf("round %d: %d incidents, want 1", i, len(got))
		}
	}
	all, _ := e.GetIncidents(ctx, IncidentFilter{})
	if len(all) != 2 {
		t.Fatalf("kept %d incidents, want 2", len(all))
	}
	if e.EvictedIncidents() != 3 {
		t.Fatalf("EvictedIncidents = %d, want 3", e.EvictedIncidents())
	}
	list, _ := e.ListIncidents(ctx, 1)
	if len(list) != 1 || list[0].IncidentID != all[1].IncidentID {
		t.Fatalf("ListIncidents(1) is not the newest incident")
	}
	if full, _ := e.ListIncidents(ctx, 0); len(full) != 2 || full[0].IncidentID != all[1].IncidentID {
		t.Fatalf("ListIncidents(0) must return all, newest first")
	}
}

func TestBounds_WindowEventDrop(t *testing.T) {
	ctx := context.Background()
	e := boundedEngine(t, 0, 3)
	for i := 0; i < 5; i++ {
		if err := e.Ingest(ctx, makeEvent("earthworm", "n1", "", "", "x"+string(rune('a'+i)), 0)); err != nil {
			t.Fatal(err)
		}
	}
	if got := windowLen(e); got != 3 {
		t.Fatalf("window holds %d events, want 3", got)
	}
	if e.DroppedWindowEvents() != 2 {
		t.Fatalf("DroppedWindowEvents = %d, want 2", e.DroppedWindowEvents())
	}
}

func TestValidateConfig_NegativeBounds(t *testing.T) {
	cfg := DefaultConfig()
	cfg.MaxIncidents = -1
	if ValidateConfig(cfg) == nil {
		t.Fatal("negative MaxIncidents must be rejected")
	}
	cfg = DefaultConfig()
	cfg.MaxWindowEvents = -1
	if ValidateConfig(cfg) == nil {
		t.Fatal("negative MaxWindowEvents must be rejected")
	}
}

func TestProperty_RepeatedCorrelateNeverExceedsMaxIncidents(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		maxInc := rapid.IntRange(1, 5).Draw(rt, "maxInc")
		e := boundedEngine(t, maxInc, 0)
		ctx := context.Background()
		steps := rapid.IntRange(1, 30).Draw(rt, "steps")
		for i := 0; i < steps; i++ {
			mod := rapid.SampledFrom([]string{"earthworm", "tlapix", "ebeecontrol", "quack"}).Draw(rt, "mod")
			node := rapid.SampledFrom([]string{"n1", "n2", "n3"}).Draw(rt, "node")
			_ = e.Ingest(ctx, makeEvent(mod, node, "", "", "x", 0))
			for j := rapid.IntRange(1, 3).Draw(rt, "calls"); j > 0; j-- {
				if _, err := e.Correlate(ctx); err != nil {
					rt.Fatal(err)
				}
			}
			all, _ := e.GetIncidents(ctx, IncidentFilter{})
			if len(all) > maxInc {
				rt.Fatalf("stored %d incidents, max %d", len(all), maxInc)
			}
		}
	})
}
