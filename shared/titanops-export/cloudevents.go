package export

import (
	"errors"

	events "github.com/mercadoalex/titanops/shared/titanops-events"
)

// The CloudEvents form of an event is defined in titanops-events (events.MarshalCloudEvent).
// The names below are kept so that existing callers compile.
//
// Wire change in F2.2: the type string is still "io.titanops.event.v1", but the data object is
// now the titanops-events shape (event_type, severity, source, trust_level, subject, evidence,
// labels), not the earlier export shape (namespace, severity, module, event_type, node, pod,
// payload, labels). Receivers must update. See docs/export-sinks.md.
// The rule that a breaking change to data publishes a new type version is waived on purpose
// (decision A17): no real receiver ever consumed the old shape. It applies again from the
// first real receiver.
const (
	// CloudEventType is the CloudEvents type string. Deprecated: use events.CloudEventType.
	CloudEventType = events.CloudEventType
	// CloudEventsContentType is the Content-Type for structured-mode JSON. Deprecated: use
	// events.CloudEventsContentType.
	CloudEventsContentType = events.CloudEventsContentType
)

// CloudEvent is the CloudEvents envelope. Deprecated: use events.CloudEvent.
type CloudEvent = events.CloudEvent

// CloudEventData is the body inside the envelope. Deprecated: use events.CloudEventData.
type CloudEventData = events.CloudEventData

// ErrMissingEventID is returned when an event has no ID. CloudEvents requires one, and receivers
// use it for idempotency.
var ErrMissingEventID = errors.New("event has no ID")

// ToCloudEvent wraps an event in a CloudEvents 1.0 envelope (events.ToCloudEvent). An event that
// fails events.Check, judged at its own time, is refused.
func ToCloudEvent(event events.Event) (CloudEvent, error) {
	if event.ID == "" {
		return CloudEvent{}, ErrMissingEventID
	}
	return events.ToCloudEvent(event)
}

// FormatCloudEvent formats an event as a structured-mode CloudEvents JSON body
// (events.MarshalCloudEvent).
func FormatCloudEvent(event events.Event) ([]byte, error) {
	if event.ID == "" {
		return nil, ErrMissingEventID
	}
	return events.MarshalCloudEvent(event)
}
