package gateway

import (
	"context"
	"errors"
	"sort"
	"time"

	events "github.com/mercadoalex/titanops/shared/titanops-events"
)

// MaxIncidentQueryLimit is the hard cap on IncidentQuery.Limit. It equals the correlation
// engine's default MaxIncidents, so a query over the in-memory engine is never cut short.
// A store never returns more than this, whatever the caller asks for.
const MaxIncidentQueryLimit = 10000

// IncidentSort names the sort of an incident query. Ties always break by id ascending, so
// the order is total and stable.
type IncidentSort string

// The sorts a store must support.
const (
	SortDetectedAtDesc IncidentSort = "-detected_at"
	SortDetectedAtAsc  IncidentSort = "detected_at"
	SortConfidenceDesc IncidentSort = "-confidence"
	SortConfidenceAsc  IncidentSort = "confidence"
)

// Valid reports whether s is a known sort.
func (s IncidentSort) Valid() bool {
	switch s {
	case SortDetectedAtDesc, SortDetectedAtAsc, SortConfidenceDesc, SortConfidenceAsc:
		return true
	}
	return false
}

// Desc reports whether the primary key sorts from high to low.
func (s IncidentSort) Desc() bool { return s == SortDetectedAtDesc || s == SortConfidenceDesc }

// ByTime reports whether the primary key is the detection time.
func (s IncidentSort) ByTime() bool { return s == SortDetectedAtDesc || s == SortDetectedAtAsc }

// IncidentPosition is a keyset position: the sort key of the last item of a page and its id.
// Key is the detection time in Unix nanoseconds for the time sorts, the confidence otherwise.
// A SQL store seeks with (key, id) > position instead of using OFFSET.
type IncidentPosition struct {
	Key int64
	ID  string
}

// IncidentQuery selects incidents. The zero value lists the newest incidents.
type IncidentQuery struct {
	// After keeps incidents detected strictly after this time. Zero means no bound.
	After time.Time
	// MinConfidence keeps incidents with confidence at or above it. Zero means no bound.
	MinConfidence int
	// Modules keeps incidents that involve at least one of these modules. Empty means all.
	Modules []string
	// Sort defaults to SortDetectedAtDesc.
	Sort IncidentSort
	// Limit is the maximum number of results. Zero or less, or above MaxIncidentQueryLimit,
	// means MaxIncidentQueryLimit.
	Limit int
	// Position, when set, returns only items that sort strictly after it.
	Position *IncidentPosition
}

// IncidentRecord is one incident as a store holds it.
type IncidentRecord struct {
	Incident events.Incident
	Extra    IncidentExtra
}

// IncidentPage is the result of a query, in query order.
type IncidentPage struct {
	Items []IncidentRecord
}

// IncidentStore is the read port of the incident API. The gateway owns it. The in-memory
// CorrelationStore, the correlation engine adapter in cmd/titanops and a future PostgreSQL
// store implement it. An implementation must honor the query, return results in the total
// order of the sort, and return an error instead of a partial or empty page when it fails.
// storetest.RunIncidentContract checks these rules.
type IncidentStore interface {
	ListIncidents(ctx context.Context, q IncidentQuery) (IncidentPage, error)
}

// ErrIncidentStoreUnavailable is what a store returns when it cannot answer.
var ErrIncidentStoreUnavailable = errors.New("incident store unavailable")

// The state words of a ModuleHealthRecord. They are the HealthState enum of the /v1 API.
const (
	HealthStateHealthy   = "healthy"
	HealthStateDegraded  = "degraded"
	HealthStateUnhealthy = "unhealthy"
)

// ModuleHealthRecord is the health of one module as a source reports it.
type ModuleHealthRecord struct {
	Module string
	// State is one of the HealthState constants. A module that is not running (stopped,
	// failed, not started) is unhealthy, with the reason in Message.
	State   string
	Message string
	// LastCheck is when the source observed the module.
	LastCheck time.Time
}

// ModuleHealthSource is the read port of the module health routes. The process that runs
// the modules implements it (cmd/titanops adapts the kernel). The gateway holds no health
// data of its own and invents none. A source returns one record per module it knows, and an
// error instead of a partial list when it cannot answer.
type ModuleHealthSource interface {
	ListModuleHealth(ctx context.Context) ([]ModuleHealthRecord, error)
}

// normalized returns q with defaults applied and the limit capped.
func (q IncidentQuery) normalized() IncidentQuery {
	if !q.Sort.Valid() {
		q.Sort = SortDetectedAtDesc
	}
	if q.Limit <= 0 || q.Limit > MaxIncidentQueryLimit {
		q.Limit = MaxIncidentQueryLimit
	}
	return q
}

func recordKey(r IncidentRecord, s IncidentSort) int64 {
	if s.ByTime() {
		return r.Incident.Time.UnixNano()
	}
	return int64(r.Incident.Confidence)
}

// ApplyIncidentQuery filters, sorts and limits records in memory. Stores that hold all
// records in memory use it, and the contract suite uses it as the reference.
func ApplyIncidentQuery(all []IncidentRecord, q IncidentQuery) []IncidentRecord {
	q = q.normalized()
	out := make([]IncidentRecord, 0, len(all))
	for _, r := range all {
		if !q.After.IsZero() && !r.Incident.Time.After(q.After) {
			continue
		}
		if r.Incident.Confidence < q.MinConfidence {
			continue
		}
		if len(q.Modules) > 0 && !anyShared(q.Modules, r.Incident.Modules) {
			continue
		}
		if q.Position != nil && !afterPosition(pageItem{Key: recordKey(r, q.Sort), ID: r.Incident.ID}, q.Position.Key, q.Position.ID, q.Sort.Desc()) {
			continue
		}
		out = append(out, r)
	}
	sort.SliceStable(out, func(i, j int) bool {
		ki, kj := recordKey(out[i], q.Sort), recordKey(out[j], q.Sort)
		if ki == kj {
			return out[i].Incident.ID < out[j].Incident.ID
		}
		if q.Sort.Desc() {
			return ki > kj
		}
		return ki < kj
	})
	if len(out) > q.Limit {
		out = out[:q.Limit]
	}
	return out
}
