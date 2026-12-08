// Package observe defines the vendor-neutral interfaces TitanOps uses to read from the outside
// world: Source (signals such as metrics) and Enricher (facts about a workload such as criticality).
// Core code depends on these, never on a vendor package. See
// docs/adr/0001-vendor-neutral-integration.md.
//
// The rule for acting on enrichment lives here once: only Present context may drive a disruptive
// action. Stale, missing, malformed or absent context may inform an alert but never an action.
package observe

import (
	stdctx "context"
	"errors"
	"fmt"
	"math"
	"time"
)

// Capabilities says what a Source or Enricher can provide. Features degrade by capability, not by
// vendor name.
type Capabilities struct {
	MetricsQuery bool // Source: answers metric queries
	EventsIngest bool // Source: delivers events
	Topology     bool // Enricher: relationships between workloads
	Ownership    bool // Enricher: who owns the workload
	Criticality  bool // Enricher: service criticality
	AnomalyScore bool // Enricher: an anomaly score
}

// Quality grades enrichment.
type Quality string

const (
	// QualityPresent: fresh and well formed. May drive disruptive actions.
	QualityPresent Quality = "present"
	// QualityStale: older than the freshness limit. For alerting only.
	QualityStale Quality = "stale"
	// QualityMissing: unavailable, failed, malformed, or no provider configured.
	QualityMissing Quality = "missing"
)

// Subject identifies the workload to enrich.
type Subject struct {
	Namespace string
	Pod       string
	Node      string
	Workload  string
}

// NamespaceClass is whether a namespace holds production workloads.
type NamespaceClass string

const (
	NamespaceUnknown       NamespaceClass = ""
	NamespaceProduction    NamespaceClass = "production"
	NamespaceNonProduction NamespaceClass = "non-production"
)

// Context is what an Enricher knows about a workload. Zero values mean "not provided".
type Context struct {
	NamespaceClass NamespaceClass
	// Criticality is 1 (low) to 5 (critical). 0 means not provided.
	Criticality int
	// AnomalyScore is 0 to 1. Nil means not provided.
	AnomalyScore *float64
	Owner        string
	// Extensions carries vendor-specific fields. They are not promised to other consumers.
	Extensions map[string]string
}

// Enrichment is an Enricher's answer.
type Enrichment struct {
	Quality    Quality
	Context    *Context
	Source     string // name of the Enricher, for the audit trail
	ObservedAt time.Time
	Reason     string // short, safe explanation when Quality is not Present
}

// AllowsDisruptiveAction is the single rule for acting on enrichment: only Present context with a
// value qualifies.
func (e Enrichment) AllowsDisruptiveAction() bool {
	return e.Quality == QualityPresent && e.Context != nil
}

// Enricher adds facts about a workload. Enrich never fails with an error: failures are reported as
// QualityMissing so callers have one path to handle.
type Enricher interface {
	Name() string
	Capabilities() Capabilities
	Enrich(ctx stdctx.Context, s Subject) Enrichment
}

// SignalQuery asks a Source a question. Expr is in the source's own language (for Prometheus,
// PromQL). At is the evaluation time; zero means now.
type SignalQuery struct {
	Expr string
	At   time.Time
}

// Sample is one value of a series.
type Sample struct {
	Labels map[string]string
	Value  float64
	Time   time.Time
}

// SignalResult is a Source's answer.
type SignalResult struct {
	Samples    []Sample
	ObservedAt time.Time
	// Dropped counts samples left out because they were NaN or beyond the sample limit.
	Dropped int
}

// Source reads signals from a backend.
type Source interface {
	Name() string
	Capabilities() Capabilities
	Query(ctx stdctx.Context, q SignalQuery) (SignalResult, error)
}

// ErrInvalidContext is returned by Validate for out-of-range values.
var ErrInvalidContext = errors.New("invalid context")

// Validate checks the ranges the classifier relies on. Nothing from a remote system is trusted
// before it passes.
func (c Context) Validate() error {
	switch c.NamespaceClass {
	case NamespaceUnknown, NamespaceProduction, NamespaceNonProduction:
	default:
		return fmt.Errorf("%w: unknown namespace class", ErrInvalidContext)
	}
	if c.Criticality < 0 || c.Criticality > 5 {
		return fmt.Errorf("%w: criticality outside 0..5", ErrInvalidContext)
	}
	if c.AnomalyScore != nil {
		v := *c.AnomalyScore
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 1 {
			return fmt.Errorf("%w: anomaly score outside 0..1", ErrInvalidContext)
		}
	}
	return nil
}

// Assess applies the quality rule to an Enrichment from any Enricher:
//   - Present with no context, or with invalid values, becomes Missing.
//   - Present older than maxAge (when ObservedAt is set) becomes Stale.
//   - Missing never carries context.
//
// maxAge <= 0 disables the age check.
func Assess(e Enrichment, now time.Time, maxAge time.Duration) Enrichment {
	switch e.Quality {
	case QualityPresent, QualityStale:
	default:
		return Enrichment{Quality: QualityMissing, Source: e.Source, Reason: reasonOr(e.Reason, "no context available")}
	}
	if e.Context == nil {
		return Enrichment{Quality: QualityMissing, Source: e.Source, Reason: "no context returned"}
	}
	if err := e.Context.Validate(); err != nil {
		return Enrichment{Quality: QualityMissing, Source: e.Source, Reason: "context was malformed"}
	}
	if e.Quality == QualityPresent && maxAge > 0 && !e.ObservedAt.IsZero() && now.Sub(e.ObservedAt) > maxAge {
		e.Quality = QualityStale
		e.Reason = "context is older than the freshness limit"
	}
	return e
}

func reasonOr(r, fallback string) string {
	if r != "" {
		return r
	}
	return fallback
}

// Guard wraps an Enricher so every answer passes through Assess and a panic becomes Missing.
// Use it around any third-party Enricher.
func Guard(e Enricher, maxAge time.Duration) Enricher {
	return &guarded{inner: e, maxAge: maxAge, now: time.Now}
}

type guarded struct {
	inner  Enricher
	maxAge time.Duration
	now    func() time.Time
}

func (g *guarded) Name() string               { return g.inner.Name() }
func (g *guarded) Capabilities() Capabilities { return g.inner.Capabilities() }

func (g *guarded) Enrich(ctx stdctx.Context, s Subject) (out Enrichment) {
	defer func() {
		if recover() != nil {
			out = Enrichment{Quality: QualityMissing, Source: g.inner.Name(), Reason: "enricher failed"}
		}
	}()
	out = g.inner.Enrich(ctx, s)
	if out.Source == "" {
		out.Source = g.inner.Name()
	}
	return Assess(out, g.now(), g.maxAge)
}

// None is the Enricher to use when no provider is configured. It never supplies context, so
// disruptive actions stay withheld.
type None struct{}

func (None) Name() string               { return "none" }
func (None) Capabilities() Capabilities { return Capabilities{} }
func (None) Enrich(stdctx.Context, Subject) Enrichment {
	return Enrichment{Quality: QualityMissing, Source: "none", Reason: "no context provider is configured"}
}
