package events

import "time"

// SchemaVersion is the schema version carried in Event.SchemaVersion.
const SchemaVersion = 1

// Severity is the platform severity scale.
type Severity string

// The severity values. The empty string is "unspecified" and is rejected by Validate.
const (
	SeverityInformational Severity = "informational"
	SeverityLow           Severity = "low"
	SeverityMedium        Severity = "medium"
	SeverityHigh          Severity = "high"
	SeverityCritical      Severity = "critical"
)

// Rank orders severities from 1 (informational) to 5 (critical). It returns 0 for
// an unknown value.
func (s Severity) Rank() int {
	switch s {
	case SeverityInformational:
		return 1
	case SeverityLow:
		return 2
	case SeverityMedium:
		return 3
	case SeverityHigh:
		return 4
	case SeverityCritical:
		return 5
	}
	return 0
}

// TrustLevel says how much the core knows about the origin of an event. It does
// not say the content is true.
type TrustLevel string

// The trust levels. The empty string is "unspecified" and is rejected by Validate.
const (
	// TrustUnauthenticated: the sender is not authenticated or cannot be attributed.
	TrustUnauthenticated TrustLevel = "unauthenticated"
	// TrustChannelAuthenticated: the core authenticated the channel and set
	// Source.Module from that identity. The content is still untrusted.
	TrustChannelAuthenticated TrustLevel = "channel_authenticated"
	// TrustInternal: produced inside the core process.
	TrustInternal TrustLevel = "internal"
)

// Source identifies the emitter.
type Source struct {
	// Module is a name from the module registry (for example "tlapix").
	Module string `json:"module"`
	// Instance is optional, for example the emitting agent's pod name.
	Instance string `json:"instance,omitempty"`
}

// Subject is what the event is about.
type Subject struct {
	Namespace    string `json:"namespace,omitempty"`
	Node         string `json:"node,omitempty"`
	Pod          string `json:"pod,omitempty"`
	ResourceKind string `json:"resource_kind,omitempty"`
	ResourceName string `json:"resource_name,omitempty"`
}

// IsZero reports whether no subject field is set.
func (s Subject) IsZero() bool { return s == Subject{} }

// Evidence is one small structured observation supporting the event.
type Evidence struct {
	Kind       string            `json:"kind"`
	Summary    string            `json:"summary,omitempty"`
	Attributes map[string]string `json:"attributes,omitempty"`
}

// Event is the neutral event. See the package comment for the trust rules. ID and Time
// are the CloudEvents id and time attributes in the JSON form.
type Event struct {
	SchemaVersion uint32
	ID            string
	Time          time.Time
	Type          string
	Severity      Severity
	Source        Source
	TrustLevel    TrustLevel
	Subject       Subject
	Evidence      []Evidence
	Labels        map[string]string
}
