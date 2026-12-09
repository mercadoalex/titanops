package gateway

import events "github.com/mercadoalex/titanops/shared/titanops-events"

// IncidentExtra carries the fields of the REST incident shape that the domain
// events.Incident does not hold: the attributes the correlation matched on and the
// outcome of the automatic action.
type IncidentExtra struct {
	MatchedAttrs  []string
	ActionTaken   bool
	ActionOutcome string
}

// FromIncident converts a domain incident to the REST response shape of
// GET /api/correlations. The JSON keys and value types are the ones the dashboard
// already reads: confidence stays an integer 0..100 and detected_at is the incident time.
func FromIncident(in events.Incident, extra IncidentExtra) CorrelatedIncident {
	return CorrelatedIncident{
		IncidentID:    in.ID,
		Modules:       append([]string(nil), in.Modules...),
		Confidence:    in.Confidence,
		Narrative:     in.Narrative,
		MatchedAttrs:  append([]string(nil), extra.MatchedAttrs...),
		DetectedAt:    in.Time,
		ActionTaken:   extra.ActionTaken,
		ActionOutcome: extra.ActionOutcome,
	}
}
