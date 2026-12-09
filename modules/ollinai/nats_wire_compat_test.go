package ollinai

import (
	"testing"
	"time"

	export "github.com/mercadoalex/titanops/shared/titanops-export"
)

// The NATS subject titanops.ollinai.events carries the legacy export.Event JSON. F2.2 moved the
// export pipeline to titanops-events types, but this body must not change for existing
// subscribers: field names, order, base64 payload, null labels.
func TestSerializeEventNATSBodyIsByteCompatible(t *testing.T) {
	ev := export.Event{
		Namespace: "prod",
		Timestamp: time.Date(2026, 12, 8, 10, 30, 0, 123_000_000, time.UTC),
		Severity:  "high",
		Module:    "ollinai",
		EventType: "deployment_risk",
		Payload:   []byte(`{"deployment_id":"d1","score":87}`),
		Node:      "worker-1",
		Pod:       "ollinai-0",
		EventID:   "6f1c0b9e-2d3a-4b5c-8d7e-1a2b3c4d5e6f",
		Labels:    map[string]string{"team": "sre"},
	}
	const want = `{"Namespace":"prod","Timestamp":"2026-12-08T10:30:00.123Z","Severity":"high","Module":"ollinai",` +
		`"EventType":"deployment_risk","Payload":"eyJkZXBsb3ltZW50X2lkIjoiZDEiLCJzY29yZSI6ODd9","Node":"worker-1",` +
		`"Pod":"ollinai-0","EventID":"6f1c0b9e-2d3a-4b5c-8d7e-1a2b3c4d5e6f","Labels":{"team":"sre"}}`
	got, err := serializeEvent(ev)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Fatalf("NATS body changed:\n got: %s\nwant: %s", got, want)
	}
}
