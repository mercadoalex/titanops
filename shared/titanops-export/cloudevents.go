package export

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"time"
)

// CloudEvents 1.0 structured-mode JSON. See https://github.com/cloudevents/spec.
const (
	// CloudEventType is the event type for a TitanOps module event. The suffix is the schema
	// version; a breaking change to Data publishes a new type (".v2") alongside it.
	CloudEventType = "io.titanops.event.v1"
	// CloudEventsContentType is the Content-Type for structured-mode JSON.
	CloudEventsContentType = "application/cloudevents+json"
)

// CloudEvent is a CloudEvents 1.0 envelope carrying a TitanOps event.
type CloudEvent struct {
	SpecVersion     string         `json:"specversion"`
	ID              string         `json:"id"`
	Source          string         `json:"source"`
	Type            string         `json:"type"`
	Time            string         `json:"time,omitempty"`
	Subject         string         `json:"subject,omitempty"`
	DataContentType string         `json:"datacontenttype"`
	Data            CloudEventData `json:"data"`
	// Extension attributes (lowercase alphanumeric, per the spec) for routing without parsing data.
	Namespace string `json:"namespace,omitempty"`
	Severity  string `json:"severity,omitempty"`
	Module    string `json:"module,omitempty"`
}

// CloudEventData is the TitanOps event body inside the envelope.
type CloudEventData struct {
	Namespace string            `json:"namespace"`
	Severity  string            `json:"severity"`
	Module    string            `json:"module"`
	EventType string            `json:"event_type"`
	Node      string            `json:"node,omitempty"`
	Pod       string            `json:"pod,omitempty"`
	Payload   string            `json:"payload"`
	Labels    map[string]string `json:"labels,omitempty"`
}

// ErrMissingEventID is returned when an event has no ID. CloudEvents requires one, and receivers
// use it for idempotency.
var ErrMissingEventID = errors.New("event has no ID")

// ToCloudEvent wraps an event in a CloudEvents 1.0 envelope.
func ToCloudEvent(event Event) (CloudEvent, error) {
	if event.EventID == "" {
		return CloudEvent{}, ErrMissingEventID
	}
	ce := CloudEvent{
		SpecVersion:     "1.0",
		ID:              event.EventID,
		Source:          "/titanops/" + url.PathEscape(event.Module),
		Type:            CloudEventType,
		DataContentType: "application/json",
		Data: CloudEventData{
			Namespace: event.Namespace,
			Severity:  event.Severity,
			Module:    event.Module,
			EventType: event.EventType,
			Node:      event.Node,
			Pod:       event.Pod,
			Payload:   string(event.Payload),
			Labels:    event.Labels,
		},
		Namespace: event.Namespace,
		Severity:  event.Severity,
		Module:    event.Module,
	}
	if !event.Timestamp.IsZero() {
		ce.Time = event.Timestamp.UTC().Format(time.RFC3339Nano)
	}
	switch {
	case event.Pod != "":
		ce.Subject = event.Pod
	case event.Node != "":
		ce.Subject = event.Node
	}
	return ce, nil
}

// FormatCloudEvent formats an event as a structured-mode CloudEvents JSON body.
func FormatCloudEvent(event Event) ([]byte, error) {
	ce, err := ToCloudEvent(event)
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(ce)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal CloudEvent: %w", err)
	}
	return data, nil
}
