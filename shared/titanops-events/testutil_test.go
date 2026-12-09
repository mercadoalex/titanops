package events

import (
	"time"
)

var fixedNow = time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

func validEvent() Event {
	return Event{
		SchemaVersion: SchemaVersion,
		ID:            "018f3c1e-7b2a-7c3d-9e4f-5a6b7c8d9e0f",
		Time:          fixedNow.Add(-time.Minute),
		Type:          "earthworm.heartbeat.missed",
		Severity:      SeverityHigh,
		Source:        Source{Module: "earthworm", Instance: "earthworm-agent-x7k2p"},
		TrustLevel:    TrustChannelAuthenticated,
		Subject:       Subject{Namespace: "payments", Node: "node-a", Pod: "api-7d9f"},
		Evidence: []Evidence{{
			Kind:       "heartbeat_gap",
			Summary:    "no heartbeat for 45s",
			Attributes: map[string]string{"gap_seconds": "45", "threshold_seconds": "30"},
		}},
		Labels: map[string]string{"app.kubernetes.io/name": "api", "tier": "backend"},
	}
}

func opts() Options { return Options{Now: fixedNow} }
