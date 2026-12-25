package main

import (
	"context"
	"log"
	"sync/atomic"

	"github.com/mercadoalex/titanops/correlation"
	"github.com/mercadoalex/titanops/gateway"
	events "github.com/mercadoalex/titanops/shared/titanops-events"
)

// incidentSource is what the adapter needs from the correlation engine. *correlation.Engine
// implements it. Its size is bounded by the engine's MaxIncidents.
type incidentSource interface {
	ListIncidents(ctx context.Context, limit int) ([]correlation.CorrelatedIncident, error)
}

// engineIncidentStore serves the engine's incidents to the gateway. It holds no copy: every
// query reads the engine, so memory stays bounded by the engine's MaxIncidents. An incident
// that fails events.CheckIncident is skipped and counted, never served.
type engineIncidentStore struct {
	src     incidentSource
	opts    events.Options
	skipped atomic.Uint64
}

var _ gateway.IncidentStore = (*engineIncidentStore)(nil)

func newEngineIncidentStore(src incidentSource, opts events.Options) *engineIncidentStore {
	return &engineIncidentStore{src: src, opts: opts}
}

// Skipped returns how many incidents were left out because they failed validation.
func (s *engineIncidentStore) Skipped() uint64 { return s.skipped.Load() }

// ListIncidents implements gateway.IncidentStore.
func (s *engineIncidentStore) ListIncidents(ctx context.Context, q gateway.IncidentQuery) (gateway.IncidentPage, error) {
	all, err := s.src.ListIncidents(ctx, 0)
	if err != nil {
		return gateway.IncidentPage{}, err
	}
	recs := make([]gateway.IncidentRecord, 0, len(all))
	for _, c := range all {
		in, err := c.ToIncident(s.opts)
		if err != nil {
			if s.skipped.Add(1) == 1 {
				// Log the first one only, by id. Never log event content.
				log.Printf("incident store: incident %s failed validation and is not served (further ones are counted only)", c.IncidentID)
			}
			continue
		}
		recs = append(recs, gateway.IncidentRecord{Incident: in, Extra: incidentExtra(c)})
	}
	return gateway.IncidentPage{Items: gateway.ApplyIncidentQuery(recs, q)}, nil
}

// incidentExtra maps the engine's action result to the API fields. ActionTaken is true only
// when the executor succeeded. An executor error is the outcome "failed" with ActionTaken false.
func incidentExtra(c correlation.CorrelatedIncident) gateway.IncidentExtra {
	extra := gateway.IncidentExtra{MatchedAttrs: append([]string(nil), c.MatchedAttributes...)}
	switch {
	case c.ActionExecuted:
		extra.ActionTaken, extra.ActionOutcome = true, "success"
	case c.ActionError != "":
		extra.ActionOutcome = "failed"
	}
	return extra
}
