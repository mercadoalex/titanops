package events

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

// CloudEvents 1.0 structured-mode JSON (https://github.com/cloudevents/spec).
const (
	// CloudEventType is the CloudEvents type for this schema. A breaking change publishes
	// ".v2" alongside it. The earlier export-package envelope used the same type string
	// with a different data shape; it was never run against a real receiver, and
	// titanops-export moves to this shape in F2.2.
	CloudEventType = "io.titanops.event.v1"
	// CloudEventsContentType is the Content-Type for structured-mode JSON.
	CloudEventsContentType = "application/cloudevents+json"
	// MaxCloudEventBytes bounds the JSON accepted by ParseCloudEvent. JSON escaping can
	// double the size of the fields, which are themselves capped at MaxEncodedSize.
	MaxCloudEventBytes = 2 * MaxEncodedSize

	sourcePrefix = "/titanops/"
)

// CloudEvent is the envelope. The extension attributes (severity, trustlevel, namespace)
// let a router filter without parsing data. They must match data on input.
type CloudEvent struct {
	SpecVersion     string         `json:"specversion"`
	ID              string         `json:"id"`
	Source          string         `json:"source"`
	Type            string         `json:"type"`
	Time            string         `json:"time"`
	Subject         string         `json:"subject,omitempty"`
	DataContentType string         `json:"datacontenttype"`
	Data            CloudEventData `json:"data"`
	Severity        string         `json:"severity"`
	TrustLevel      string         `json:"trustlevel"`
	Namespace       string         `json:"namespace,omitempty"`
}

// CloudEventData is the body inside the envelope. The event id and time are the envelope's.
type CloudEventData struct {
	SchemaVersion uint32            `json:"schema_version"`
	EventType     string            `json:"event_type"`
	Severity      Severity          `json:"severity"`
	Source        Source            `json:"source"`
	TrustLevel    TrustLevel        `json:"trust_level"`
	Subject       Subject           `json:"subject"`
	Evidence      []Evidence        `json:"evidence,omitempty"`
	Labels        map[string]string `json:"labels,omitempty"`
}

// ToCloudEvent wraps a valid event in a CloudEvents envelope. It refuses an event that
// fails Validate (judged at the event's own time, so an old event can still be exported),
// so a sink never emits something a receiver would reject.
func ToCloudEvent(e Event) (CloudEvent, error) {
	if e.Time.IsZero() {
		return CloudEvent{}, &ValidationError{Violations: []Violation{{Field: "time", Code: CodeRequired, Message: "required"}}}
	}
	if err := Check(e, Options{Now: e.Time}); err != nil {
		return CloudEvent{}, err
	}
	return CloudEvent{
		SpecVersion:     "1.0",
		ID:              e.ID,
		Source:          sourcePrefix + e.Source.Module,
		Type:            CloudEventType,
		Time:            e.Time.UTC().Format(time.RFC3339Nano),
		Subject:         subjectString(e.Subject),
		DataContentType: "application/json",
		Data: CloudEventData{
			SchemaVersion: e.SchemaVersion, EventType: e.Type, Severity: e.Severity, Source: e.Source,
			TrustLevel: e.TrustLevel, Subject: e.Subject, Evidence: e.Evidence, Labels: e.Labels,
		},
		Severity:   string(e.Severity),
		TrustLevel: string(e.TrustLevel),
		Namespace:  e.Subject.Namespace,
	}, nil
}

// MarshalCloudEvent returns the structured-mode JSON body for a valid event.
func MarshalCloudEvent(e Event) ([]byte, error) {
	ce, err := ToCloudEvent(e)
	if err != nil {
		return nil, err
	}
	return json.Marshal(ce)
}

// ParseCloudEvent decodes structured-mode JSON into an Event. It checks the envelope
// (size, spec version, type, content type, unknown fields, trailing data, and that the
// source and extension attributes agree with data), but it does not validate the event:
// call Validate or Check on the result, with the receiver's clock and module registry.
func ParseCloudEvent(b []byte) (Event, error) {
	if len(b) > MaxCloudEventBytes {
		return Event{}, fmt.Errorf("cloud event is larger than %d bytes", MaxCloudEventBytes)
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var ce CloudEvent
	if err := dec.Decode(&ce); err != nil {
		return Event{}, fmt.Errorf("decode cloud event: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return Event{}, errors.New("decode cloud event: trailing data after the JSON object")
	}
	switch {
	case ce.SpecVersion != "1.0":
		return Event{}, errors.New("unsupported specversion")
	case ce.Type != CloudEventType:
		return Event{}, errors.New("unsupported cloud event type")
	case ce.DataContentType != "application/json":
		return Event{}, errors.New("unsupported datacontenttype")
	case ce.Source != sourcePrefix+ce.Data.Source.Module:
		return Event{}, errors.New("source does not match data.source.module")
	case ce.Severity != string(ce.Data.Severity):
		return Event{}, errors.New("severity extension does not match data.severity")
	case ce.TrustLevel != string(ce.Data.TrustLevel):
		return Event{}, errors.New("trustlevel extension does not match data.trust_level")
	case ce.Namespace != ce.Data.Subject.Namespace:
		return Event{}, errors.New("namespace extension does not match data.subject.namespace")
	}
	t, err := time.Parse(time.RFC3339Nano, ce.Time)
	if err != nil {
		return Event{}, errors.New("time is not RFC 3339")
	}
	return Event{
		SchemaVersion: ce.Data.SchemaVersion, ID: ce.ID, Time: t.UTC(), Type: ce.Data.EventType,
		Severity: ce.Data.Severity, Source: ce.Data.Source, TrustLevel: ce.Data.TrustLevel,
		Subject: ce.Data.Subject, Evidence: ce.Data.Evidence, Labels: ce.Data.Labels,
	}, nil
}

// subjectString is a readable CloudEvents subject, derived from the subject fields.
func subjectString(s Subject) string {
	var parts []string
	switch {
	case s.Pod != "":
		parts = []string{"pod", s.Namespace, s.Pod}
	case s.Node != "":
		parts = []string{"node", s.Node}
	case s.ResourceKind != "":
		parts = []string{strings.ToLower(s.ResourceKind), s.Namespace, s.ResourceName}
	case s.Namespace != "":
		parts = []string{"namespace", s.Namespace}
	}
	out := parts[:0:0]
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, "/")
}
