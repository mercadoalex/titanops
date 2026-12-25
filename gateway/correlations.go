package gateway

import (
	"context"
	"sync"
	"time"

	events "github.com/mercadoalex/titanops/shared/titanops-events"
)

type storedIncident struct {
	incident events.Incident
	extra    IncidentExtra
}

// CorrelationStore provides thread-safe in-memory storage for correlated incidents.
// It stores the domain events.Incident and converts to the REST shape on read.
type CorrelationStore struct {
	mu        sync.RWMutex
	opts      events.Options
	incidents []storedIncident
}

// NewCorrelationStore creates a new empty correlation store.
func NewCorrelationStore() *CorrelationStore {
	return &CorrelationStore{incidents: make([]storedIncident, 0)}
}

// SetOptions sets the validation options (clock, registry, time window) used by AddIncident.
func (s *CorrelationStore) SetOptions(opts events.Options) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.opts = opts
}

// AddIncident records a correlated incident. It rejects an incident that fails
// events.CheckIncident (confidence outside 0..100, an id that is not a UUID v7, no
// linked events, secrets or control characters in text) so the API never serves it.
func (s *CorrelationStore) AddIncident(_ context.Context, in events.Incident, extra IncidentExtra) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := events.CheckIncident(in, s.opts); err != nil {
		return err
	}
	s.incidents = append(s.incidents, storedIncident{incident: in, extra: extra})
	return nil
}

// Since returns all incidents detected after the given time, in the REST shape.
func (s *CorrelationStore) Since(_ context.Context, since time.Time) []CorrelatedIncident {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var result []CorrelatedIncident
	for _, st := range s.incidents {
		if t := st.incident.Time; t.After(since) || t.Equal(since) {
			result = append(result, FromIncident(st.incident, st.extra))
		}
	}
	return result
}

// ListIncidents implements IncidentStore over the in-memory list.
func (s *CorrelationStore) ListIncidents(ctx context.Context, q IncidentQuery) (IncidentPage, error) {
	if err := ctx.Err(); err != nil {
		return IncidentPage{}, err
	}
	s.mu.RLock()
	all := make([]IncidentRecord, len(s.incidents))
	for i, st := range s.incidents {
		all[i] = IncidentRecord{Incident: st.incident, Extra: st.extra}
	}
	s.mu.RUnlock()
	return IncidentPage{Items: ApplyIncidentQuery(all, q)}, nil
}

var _ IncidentStore = (*CorrelationStore)(nil)
