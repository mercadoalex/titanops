package events

import (
	"errors"
	"fmt"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	eventsv1 "github.com/mercadoalex/titanops/shared/titanops-events/gen/titanops/events/v1"
)

var severityToProto = map[Severity]eventsv1.Severity{
	SeverityInformational: eventsv1.Severity_SEVERITY_INFORMATIONAL,
	SeverityLow:           eventsv1.Severity_SEVERITY_LOW,
	SeverityMedium:        eventsv1.Severity_SEVERITY_MEDIUM,
	SeverityHigh:          eventsv1.Severity_SEVERITY_HIGH,
	SeverityCritical:      eventsv1.Severity_SEVERITY_CRITICAL,
}

var trustToProto = map[TrustLevel]eventsv1.TrustLevel{
	TrustUnauthenticated:      eventsv1.TrustLevel_TRUST_LEVEL_UNAUTHENTICATED,
	TrustChannelAuthenticated: eventsv1.TrustLevel_TRUST_LEVEL_CHANNEL_AUTHENTICATED,
	TrustInternal:             eventsv1.TrustLevel_TRUST_LEVEL_INTERNAL,
}

// ToProto converts the domain event to its wire message. A severity or trust level the
// schema does not know becomes UNSPECIFIED, which Validate rejects after a round trip.
func ToProto(e Event) *eventsv1.Event {
	p := &eventsv1.Event{
		SchemaVersion: e.SchemaVersion,
		EventId:       e.ID,
		Type:          e.Type,
		Severity:      severityToProto[e.Severity],
		TrustLevel:    trustToProto[e.TrustLevel],
		Source:        &eventsv1.Source{Module: e.Source.Module, Instance: e.Source.Instance},
		Subject: &eventsv1.Subject{
			Namespace: e.Subject.Namespace, Node: e.Subject.Node, Pod: e.Subject.Pod,
			ResourceKind: e.Subject.ResourceKind, ResourceName: e.Subject.ResourceName,
		},
		Labels: cloneMap(e.Labels),
	}
	if !e.Time.IsZero() {
		p.Time = timestamppb.New(e.Time)
	}
	for _, ev := range e.Evidence {
		p.Evidence = append(p.Evidence, &eventsv1.Evidence{Kind: ev.Kind, Summary: ev.Summary, Attributes: cloneMap(ev.Attributes)})
	}
	return p
}

// FromProto converts a wire message to the domain event. It fails on an enum value this
// version does not know (a newer sender). It does not validate: call Validate on the result.
func FromProto(p *eventsv1.Event) (Event, error) {
	if p == nil {
		return Event{}, errors.New("nil event")
	}
	e := Event{
		SchemaVersion: p.GetSchemaVersion(),
		ID:            p.GetEventId(),
		Type:          p.GetType(),
		Source:        Source{Module: p.GetSource().GetModule(), Instance: p.GetSource().GetInstance()},
		Subject: Subject{
			Namespace: p.GetSubject().GetNamespace(), Node: p.GetSubject().GetNode(), Pod: p.GetSubject().GetPod(),
			ResourceKind: p.GetSubject().GetResourceKind(), ResourceName: p.GetSubject().GetResourceName(),
		},
		Labels: cloneMap(p.GetLabels()),
	}
	if p.GetTime() != nil {
		if err := p.GetTime().CheckValid(); err != nil {
			return Event{}, fmt.Errorf("invalid time: %w", err)
		}
		e.Time = p.GetTime().AsTime()
	}
	switch p.GetSeverity() {
	case eventsv1.Severity_SEVERITY_UNSPECIFIED:
	default:
		s, ok := protoToSeverity(p.GetSeverity())
		if !ok {
			return Event{}, fmt.Errorf("unknown severity value %d", int32(p.GetSeverity()))
		}
		e.Severity = s
	}
	switch p.GetTrustLevel() {
	case eventsv1.TrustLevel_TRUST_LEVEL_UNSPECIFIED:
	default:
		t, ok := protoToTrust(p.GetTrustLevel())
		if !ok {
			return Event{}, fmt.Errorf("unknown trust level value %d", int32(p.GetTrustLevel()))
		}
		e.TrustLevel = t
	}
	for _, ev := range p.GetEvidence() {
		e.Evidence = append(e.Evidence, Evidence{Kind: ev.GetKind(), Summary: ev.GetSummary(), Attributes: cloneMap(ev.GetAttributes())})
	}
	return e, nil
}

func protoToSeverity(s eventsv1.Severity) (Severity, bool) {
	for k, v := range severityToProto {
		if v == s {
			return k, true
		}
	}
	return "", false
}

func protoToTrust(t eventsv1.TrustLevel) (TrustLevel, bool) {
	for k, v := range trustToProto {
		if v == t {
			return k, true
		}
	}
	return "", false
}

// MarshalProto encodes the event in protobuf wire format (deterministic order).
func MarshalProto(e Event) ([]byte, error) {
	return proto.MarshalOptions{Deterministic: true}.Marshal(ToProto(e))
}

// UnmarshalProto decodes protobuf bytes. It rejects input larger than MaxEncodedSize
// before parsing. It does not validate the event: call Validate on the result.
func UnmarshalProto(b []byte) (Event, error) {
	if len(b) > MaxEncodedSize {
		return Event{}, fmt.Errorf("encoded event is larger than %d bytes", MaxEncodedSize)
	}
	var p eventsv1.Event
	if err := proto.Unmarshal(b, &p); err != nil {
		return Event{}, fmt.Errorf("decode event: %w", err)
	}
	return FromProto(&p)
}

func cloneMap(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}
