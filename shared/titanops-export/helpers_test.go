package export

import (
	events "github.com/mercadoalex/titanops/shared/titanops-events"
)

// dom maps a legacy event to a domain event without validating it, so tests can feed the
// formatters and backends values that FromLegacy would reject. The event id is copied as is.
func dom(e Event) events.Event {
	out := events.Event{
		SchemaVersion: events.SchemaVersion,
		ID:            e.EventID,
		Time:          e.Timestamp,
		Type:          legacyModuleName(e.Module) + "." + e.EventType,
		Severity:      events.Severity(e.Severity),
		Source:        events.Source{Module: e.Module},
		TrustLevel:    events.TrustInternal,
		Subject:       events.Subject{Namespace: e.Namespace, Node: e.Node, Pod: e.Pod},
		Labels:        e.Labels,
	}
	if len(e.Payload) > 0 {
		out.Evidence = []events.Evidence{{Kind: LegacyPayloadKind, Summary: string(e.Payload)}}
	}
	return out
}
