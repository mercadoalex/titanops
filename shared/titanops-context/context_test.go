package observe

import (
	stdctx "context"
	"errors"
	"math"
	"testing"
	"time"
)

var now = time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

func f64(v float64) *float64 { return &v }

func goodCtx() *Context {
	return &Context{NamespaceClass: NamespaceProduction, Criticality: 3, AnomalyScore: f64(0.4)}
}

func TestValidate(t *testing.T) {
	if err := goodCtx().Validate(); err != nil {
		t.Fatal(err)
	}
	if err := (Context{}).Validate(); err != nil {
		t.Errorf("an empty context (nothing provided) is valid: %v", err)
	}
	bad := map[string]Context{
		"unknown class":  {NamespaceClass: "staging"},
		"criticality -1": {Criticality: -1},
		"criticality 6":  {Criticality: 6},
		"score above 1":  {AnomalyScore: f64(1.0001)},
		"score below 0":  {AnomalyScore: f64(-0.0001)},
		"score NaN":      {AnomalyScore: f64(math.NaN())},
		"score +Inf":     {AnomalyScore: f64(math.Inf(1))},
	}
	for name, c := range bad {
		if err := c.Validate(); !errors.Is(err, ErrInvalidContext) {
			t.Errorf("%s: want ErrInvalidContext, got %v", name, err)
		}
	}
	for _, edge := range []Context{{Criticality: 5}, {Criticality: 0}, {AnomalyScore: f64(0)}, {AnomalyScore: f64(1)}} {
		if err := edge.Validate(); err != nil {
			t.Errorf("boundary value rejected: %+v: %v", edge, err)
		}
	}
}

func TestAssess(t *testing.T) {
	fresh := Enrichment{Quality: QualityPresent, Context: goodCtx(), Source: "x", ObservedAt: now.Add(-time.Minute)}
	if got := Assess(fresh, now, 5*time.Minute); got.Quality != QualityPresent || !got.AllowsDisruptiveAction() {
		t.Errorf("fresh context must stay present: %+v", got)
	}
	old := fresh
	old.ObservedAt = now.Add(-6 * time.Minute)
	if got := Assess(old, now, 5*time.Minute); got.Quality != QualityStale || got.AllowsDisruptiveAction() || got.Context == nil {
		t.Errorf("old context must become stale and keep its data for alerting: %+v", got)
	}
	if got := Assess(old, now, 0); got.Quality != QualityPresent {
		t.Errorf("maxAge 0 disables the age check: %+v", got)
	}
	noTime := fresh
	noTime.ObservedAt = time.Time{}
	if got := Assess(noTime, now, 5*time.Minute); got.Quality != QualityPresent {
		t.Errorf("no ObservedAt means no age check: %+v", got)
	}

	cases := map[string]Enrichment{
		"present without context": {Quality: QualityPresent, Source: "x"},
		"invalid values":          {Quality: QualityPresent, Source: "x", Context: &Context{Criticality: 9}},
		"unknown quality":         {Quality: "great", Source: "x", Context: goodCtx()},
		"empty quality":           {Source: "x", Context: goodCtx()},
		"missing with context":    {Quality: QualityMissing, Source: "x", Context: goodCtx()},
	}
	for name, e := range cases {
		got := Assess(e, now, time.Minute)
		if got.Quality != QualityMissing || got.Context != nil || got.AllowsDisruptiveAction() || got.Reason == "" {
			t.Errorf("%s: want missing with no context and a reason, got %+v", name, got)
		}
	}
}

func TestAllowsDisruptiveActionOnlyForPresent(t *testing.T) {
	for _, q := range []Quality{QualityStale, QualityMissing, ""} {
		if (Enrichment{Quality: q, Context: goodCtx()}).AllowsDisruptiveAction() {
			t.Errorf("quality %q must not allow disruptive actions", q)
		}
	}
	if !(Enrichment{Quality: QualityPresent, Context: goodCtx()}).AllowsDisruptiveAction() {
		t.Error("present with context must allow")
	}
	if (Enrichment{Quality: QualityPresent}).AllowsDisruptiveAction() {
		t.Error("present without context must not allow")
	}
}

type fakeEnricher struct {
	name string
	fn   func() Enrichment
}

func (f fakeEnricher) Name() string               { return f.name }
func (f fakeEnricher) Capabilities() Capabilities { return Capabilities{Criticality: true} }
func (f fakeEnricher) Enrich(stdctx.Context, Subject) Enrichment {
	return f.fn()
}

func TestGuard(t *testing.T) {
	g := func(fn func() Enrichment) Enrichment {
		return Guard(fakeEnricher{"fake", fn}, 5*time.Minute).Enrich(stdctx.Background(), Subject{})
	}
	if got := g(func() Enrichment { panic("boom") }); got.Quality != QualityMissing || got.Source != "fake" || got.Reason != "enricher failed" {
		t.Errorf("a panic must become missing: %+v", got)
	}
	if got := g(func() Enrichment { return Enrichment{Quality: QualityPresent, Context: &Context{Criticality: 7}} }); got.Quality != QualityMissing {
		t.Errorf("invalid context must become missing: %+v", got)
	}
	got := g(func() Enrichment { return Enrichment{Quality: QualityPresent, Context: goodCtx()} })
	if got.Quality != QualityPresent || got.Source != "fake" {
		t.Errorf("a good answer passes through with the source filled in: %+v", got)
	}
	if e := Guard(fakeEnricher{"fake", nil}, 0); e.Name() != "fake" || !e.Capabilities().Criticality {
		t.Error("Guard must delegate Name and Capabilities")
	}
}

func TestNoneNeverAllowsAction(t *testing.T) {
	e := None{}.Enrich(stdctx.Background(), Subject{Pod: "p"})
	if e.Quality != QualityMissing || e.AllowsDisruptiveAction() || e.Source != "none" {
		t.Errorf("%+v", e)
	}
}

func TestRegistry(t *testing.T) {
	r := NewRegistry()
	if err := r.RegisterEnricher(fakeEnricher{"b", nil}, time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := r.RegisterEnricher(fakeEnricher{"a", nil}, time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := r.RegisterEnricher(fakeEnricher{"a", nil}, time.Minute); !errors.Is(err, ErrDuplicate) {
		t.Errorf("duplicate: %v", err)
	}
	if err := r.RegisterEnricher(fakeEnricher{"", nil}, time.Minute); err == nil {
		t.Error("empty name must be refused")
	}
	if got := r.EnricherNames(); len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Errorf("names must be sorted: %v", got)
	}
	if _, err := r.Enricher("nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown: %v", err)
	}
	// Registered enrichers are guarded: a panicking one yields missing, not a crash.
	r.RegisterEnricher(fakeEnricher{"p", func() Enrichment { panic("x") }}, time.Minute)
	e, _ := r.Enricher("p")
	if got := e.Enrich(stdctx.Background(), Subject{}); got.Quality != QualityMissing {
		t.Errorf("registry must guard enrichers: %+v", got)
	}
	ps := NewPrometheusSource(PrometheusConfig{URL: "https://x"})
	if err := r.RegisterSource(ps); err != nil {
		t.Fatal(err)
	}
	if err := r.RegisterSource(ps); !errors.Is(err, ErrDuplicate) {
		t.Errorf("duplicate source: %v", err)
	}
	if s, err := r.Source("prometheus"); err != nil || s.Name() != "prometheus" {
		t.Errorf("%v", err)
	}
	if names := r.SourceNames(); len(names) != 1 || names[0] != "prometheus" {
		t.Errorf("%v", names)
	}
}
