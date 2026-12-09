package export

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	events "github.com/mercadoalex/titanops/shared/titanops-events"
)

// Legacy edge shape. Event (exporter.go) is the shape the in-repo modules still build until
// F2.3 moves them to events.Event. The export pipeline, the kernel bus and the correlation
// engine use events.Event. FromLegacy and ToLegacy convert at the edge.
//
// The conversion is lossy by design:
//   - Payload becomes one evidence item of kind legacy_payload. Its summary is the payload
//     with invalid UTF-8 and control characters removed, cut to events.MaxSummaryLen bytes at
//     a rune boundary. ToLegacy returns that summary, not the original bytes.
//   - Subject keeps only Namespace, Node and Pod.
const (
	// LegacyPayloadKind is the evidence kind that carries the legacy payload.
	LegacyPayloadKind = "legacy_payload"
	// LegacyEventIDLabel holds the original EventID when it is not a valid event id.
	LegacyEventIDLabel = "legacy_event_id"

	attrPayloadBytes     = "payload_bytes"
	attrPayloadTruncated = "payload_truncated"
)

// LegacyOptions tunes FromLegacy. The zero value is valid.
type LegacyOptions struct {
	// Now is the clock used for a zero Timestamp. Zero means time.Now().
	Now time.Time
	// Check is passed to events.Check. If Check.Now is zero, the event is judged at its own
	// time (as events.ToCloudEvent does), so an old event can still be exported. The replay
	// window is the receiver's rule, not the converter's.
	Check events.Options
}

// FromLegacy converts a legacy event to a domain event and validates it with events.Check.
// An invalid event (module outside the registry, unknown severity, bad namespace, a label that
// is not a Kubernetes label value, a secret-looking payload, and so on) returns an error and no
// event, so the caller must drop it. The error text never contains the rejected values.
//
// The result has TrustInternal. Call FromLegacy only from in-core code on events built by
// in-process modules. Wire input must never use it: it must go through events.ApplyIdentity
// and events.CheckWire instead.
//
// Mapping: Module to Source.Module, EventType to Type "<module>.<event_type>" (dashes in the
// module name become underscores), Namespace, Node and Pod to Subject, Labels copied. A valid
// UUID v4 or v7 EventID is kept. Any other EventID (earthworm uses "ew-<nanos>") is replaced by
// a new UUID v7 and the original goes to the label legacy_event_id; an empty one gets a new
// UUID v7 and no label. A zero Timestamp becomes now, in UTC.
func FromLegacy(e Event, opts LegacyOptions) (events.Event, error) {
	if e.Module == "" || e.EventType == "" {
		return events.Event{}, errors.New("legacy event: module and event_type are required")
	}
	if _, reserved := e.Labels[LegacyEventIDLabel]; reserved {
		return events.Event{}, fmt.Errorf("legacy event: label %q is reserved", LegacyEventIDLabel)
	}
	ts := e.Timestamp
	if ts.IsZero() {
		ts = opts.Now
		if ts.IsZero() {
			ts = time.Now()
		}
	}
	out := events.Event{
		SchemaVersion: events.SchemaVersion,
		ID:            e.EventID,
		Time:          ts.UTC(),
		Type:          legacyModuleName(e.Module) + "." + e.EventType,
		Severity:      events.Severity(e.Severity),
		Source:        events.Source{Module: e.Module},
		TrustLevel:    events.TrustInternal,
		Subject:       events.Subject{Namespace: e.Namespace, Node: e.Node, Pod: e.Pod},
	}
	if len(e.Labels) > 0 {
		out.Labels = make(map[string]string, len(e.Labels)+1)
		for k, v := range e.Labels {
			out.Labels[k] = v
		}
	}
	if !validEventID(e.EventID) {
		out.ID = events.NewUUIDv7()
		if out.ID == "" {
			return events.Event{}, errors.New("legacy event: cannot generate an event id")
		}
		if e.EventID != "" {
			if out.Labels == nil {
				out.Labels = map[string]string{}
			}
			out.Labels[LegacyEventIDLabel] = e.EventID
		}
	}
	if len(e.Payload) > 0 {
		out.Evidence = []events.Evidence{legacyPayloadEvidence(e.Payload)}
	}
	chk := opts.Check
	if chk.Now.IsZero() {
		chk.Now = out.Time
	}
	if out.Source.Module == ollinaiModule && out.Type == ollinaiDeploymentRiskType {
		if ev, ok := deploymentEvidence(e.Payload); ok {
			withDeployment := out
			withDeployment.Evidence = append(append([]events.Evidence(nil), out.Evidence...), ev)
			// If the evidence does not validate (for example a secret-looking service name),
			// retry with the risk score alone, then without it.
			if events.Check(withDeployment, chk) != nil {
				ev.Attributes = map[string]string{"risk_score": ev.Attributes["risk_score"]}
				withDeployment.Evidence = append(append([]events.Evidence(nil), out.Evidence...), ev)
			}
			if events.Check(withDeployment, chk) == nil {
				out = withDeployment
			}
		}
	}
	if err := events.Check(out, chk); err != nil {
		return events.Event{}, fmt.Errorf("legacy event rejected: %w", err)
	}
	return out, nil
}

// The correlation engine reads a "deployment" evidence item on ollinai.deployment_risk events
// (correlation.EvidenceKindDeployment and its Attr* names). The strings are repeated here
// because titanops-export cannot import correlation. correlation has a test that fails if
// they drift.
const (
	ollinaiModule             = "ollinai"
	ollinaiDeploymentRiskType = "ollinai.deployment_risk"
	deploymentEvidenceKind    = "deployment"
	maxDeploymentAttrLen      = 128
)

// deploymentEvidence builds the deployment evidence from an ollinai deployment_risk JSON
// payload. It returns false if the payload is not JSON (for example cut at the size limit) or
// the risk score is outside 0 to 100, so a bad payload never earns a bonus.
func deploymentEvidence(payload []byte) (events.Evidence, bool) {
	var p struct {
		Service   string `json:"service"`
		CommitSHA string `json:"commit_sha"`
		Deployer  string `json:"deployer"`
		RiskScore *int   `json:"risk_score"`
	}
	if len(payload) == 0 || json.Unmarshal(payload, &p) != nil || p.RiskScore == nil {
		return events.Evidence{}, false
	}
	if *p.RiskScore < 0 || *p.RiskScore > 100 {
		return events.Evidence{}, false
	}
	attrs := map[string]string{"risk_score": strconv.Itoa(*p.RiskScore)}
	for k, v := range map[string]string{"service": p.Service, "commit_sha": p.CommitSHA, "deployer": p.Deployer} {
		v = cleanText(v)
		if len(v) > maxDeploymentAttrLen {
			n := maxDeploymentAttrLen
			for n > 0 && !utf8.RuneStart(v[n]) {
				n--
			}
			v = v[:n]
		}
		if v != "" {
			attrs[k] = v
		}
	}
	return events.Evidence{Kind: deploymentEvidenceKind, Summary: "deployment risk", Attributes: attrs}, true
}

// ToLegacy converts a domain event to the legacy shape for consumers that still use it
// (vendor formats, module-facing code). Payload is the legacy_payload summary if the event has
// one, so it is lossy for events that did not come from FromLegacy. The original EventID is
// restored from the label legacy_event_id, which is then removed from Labels. EventType loses the
// "<module>." prefix.
func ToLegacy(e events.Event) Event {
	out := Event{
		Namespace: e.Subject.Namespace,
		Timestamp: e.Time,
		Severity:  string(e.Severity),
		Module:    e.Source.Module,
		EventType: strings.TrimPrefix(e.Type, legacyModuleName(e.Source.Module)+"."),
		Node:      e.Subject.Node,
		Pod:       e.Subject.Pod,
		EventID:   e.ID,
	}
	if len(e.Labels) > 0 {
		out.Labels = make(map[string]string, len(e.Labels))
		for k, v := range e.Labels {
			if k == LegacyEventIDLabel {
				out.EventID = v
				continue
			}
			out.Labels[k] = v
		}
		if len(out.Labels) == 0 {
			out.Labels = nil
		}
	}
	for _, ev := range e.Evidence {
		if ev.Kind == LegacyPayloadKind {
			out.Payload = []byte(ev.Summary)
			break
		}
	}
	return out
}

func legacyModuleName(m string) string { return strings.ReplaceAll(m, "-", "_") }

// validEventID reports whether id is a lower-case UUID v4 or v7, the form events.Check accepts.
func validEventID(id string) bool {
	if len(id) != 36 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		case 14:
			if c != '4' && c != '7' {
				return false
			}
		case 19:
			if c != '8' && c != '9' && c != 'a' && c != 'b' {
				return false
			}
		default:
			if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
				return false
			}
		}
	}
	return true
}

func legacyPayloadEvidence(payload []byte) events.Evidence {
	s := cleanText(string(payload))
	truncated := false
	if len(s) > events.MaxSummaryLen {
		n := events.MaxSummaryLen
		for n > 0 && !utf8.RuneStart(s[n]) {
			n--
		}
		s = s[:n]
		truncated = true
	}
	return events.Evidence{
		Kind:    LegacyPayloadKind,
		Summary: s,
		Attributes: map[string]string{
			attrPayloadBytes:     strconv.Itoa(len(payload)),
			attrPayloadTruncated: strconv.FormatBool(truncated),
		},
	}
}

// cleanText removes invalid UTF-8, control characters and Unicode format characters, which
// events.Check rejects in free text.
func cleanText(s string) string {
	s = strings.ToValidUTF8(s, "")
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029' {
			return -1
		}
		return r
	}, s)
}
