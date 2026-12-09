package events

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Incident limits and names.
const (
	// IncidentType is the Event.Type of the event form of an Incident.
	IncidentType = "correlation.incident.detected"
	// MaxIncidentLinks is the number of linked event ids ToEvent keeps. An event holds
	// 16 evidence items: one for the incident and one per link.
	MaxIncidentLinks = MaxEvidence - 1
	// MaxIncidentModules bounds Incident.Modules.
	MaxIncidentModules = 16

	incidentKind  = "incident"
	eventRefKind  = "event_ref"
	attrConf      = "confidence"
	attrTotal     = "events_total"
	attrModules   = "modules"
	attrRefID     = "id"
	incidentTrust = TrustInternal
)

var reUUIDv7 = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

// Incident is a group of correlated events that the core judged worth a human's attention.
// The core builds it, so its event form carries TrustInternal.
type Incident struct {
	// ID is a lower-case UUID v7 (see NewUUIDv7). A v4 id is rejected.
	ID   string
	Time time.Time
	// Severity is required.
	Severity Severity
	// Confidence is the engine's confidence, 0 to 100 inclusive.
	Confidence int
	// Narrative is a short human-readable explanation, at most MaxSummaryLen bytes.
	Narrative string
	Subject   Subject
	// Modules are the modules that contributed events. At most MaxIncidentModules.
	Modules []string
	// EventIDs are the ids of the linked events, at least one, without duplicates.
	EventIDs []string
	// EventsTotal is the true number of linked events when EventIDs is a truncated
	// list. Zero means len(EventIDs). IncidentFromEvent sets it from the event.
	EventsTotal int
	Labels      map[string]string
}

// ToEvent returns the neutral event form: type IncidentType, source module "correlation",
// TrustInternal. Evidence item 0 has kind "incident" (summary: the narrative; attributes
// confidence, events_total and modules). It is followed by one "event_ref" item per linked
// event (attribute id), at most MaxIncidentLinks. When there are more links, the extra
// ones are dropped and events_total keeps the true count, so the truncation is visible.
// ToEvent does not validate; run CheckIncident first.
func (in Incident) ToEvent() Event {
	total := len(in.EventIDs)
	if in.EventsTotal > total {
		total = in.EventsTotal
	}
	attrs := map[string]string{
		attrConf:  strconv.Itoa(in.Confidence),
		attrTotal: strconv.Itoa(total),
	}
	if len(in.Modules) > 0 {
		attrs[attrModules] = strings.Join(in.Modules, ",")
	}
	ev := make([]Evidence, 0, 1+MaxIncidentLinks)
	ev = append(ev, Evidence{Kind: incidentKind, Summary: in.Narrative, Attributes: attrs})
	for i, id := range in.EventIDs {
		if i >= MaxIncidentLinks {
			break
		}
		ev = append(ev, Evidence{Kind: eventRefKind, Attributes: map[string]string{attrRefID: id}})
	}
	var labels map[string]string
	if len(in.Labels) > 0 {
		labels = make(map[string]string, len(in.Labels))
		for k, v := range in.Labels {
			labels[k] = v
		}
	}
	return Event{
		SchemaVersion: SchemaVersion,
		ID:            in.ID,
		Time:          in.Time,
		Type:          IncidentType,
		Severity:      in.Severity,
		Source:        Source{Module: "correlation"},
		TrustLevel:    incidentTrust,
		Subject:       in.Subject,
		Evidence:      ev,
		Labels:        labels,
	}
}

// IncidentFromEvent is the reverse of ToEvent. It rejects an event of another type, from
// another module, without TrustInternal (an incident is built by the core, never read
// from the wire) or whose evidence does not have the shape ToEvent writes. It parses; it
// does not validate: call CheckIncident on the result. A truncated link list comes back
// with EventsTotal set to the true count.
func IncidentFromEvent(e Event) (Incident, error) {
	switch {
	case e.Type != IncidentType:
		return Incident{}, errors.New("events: not an incident event")
	case e.Source.Module != "correlation":
		return Incident{}, errors.New("events: incident event must come from module correlation")
	case e.TrustLevel != TrustInternal:
		return Incident{}, errors.New("events: incident event must have trust_level internal")
	case len(e.Evidence) == 0 || e.Evidence[0].Kind != incidentKind:
		return Incident{}, errors.New("events: incident event has no incident evidence item")
	}
	head := e.Evidence[0]
	conf, err := strconv.Atoi(head.Attributes[attrConf])
	if err != nil {
		return Incident{}, errors.New("events: incident confidence is not an integer")
	}
	total, err := strconv.Atoi(head.Attributes[attrTotal])
	if err != nil || total < 0 {
		return Incident{}, errors.New("events: incident events_total is not a non-negative integer")
	}
	in := Incident{
		ID: e.ID, Time: e.Time, Severity: e.Severity, Confidence: conf,
		Narrative: head.Summary, Subject: e.Subject,
	}
	if m := head.Attributes[attrModules]; m != "" {
		in.Modules = strings.Split(m, ",")
	}
	for i, ev := range e.Evidence[1:] {
		if ev.Kind != eventRefKind || ev.Attributes[attrRefID] == "" {
			return Incident{}, fmt.Errorf("events: incident evidence[%d] is not an event_ref with an id", i+1)
		}
		in.EventIDs = append(in.EventIDs, ev.Attributes[attrRefID])
	}
	if total > len(in.EventIDs) {
		in.EventsTotal = total
	} else if total != len(in.EventIDs) {
		return Incident{}, errors.New("events: incident events_total is smaller than the number of links")
	}
	if len(e.Labels) > 0 {
		in.Labels = make(map[string]string, len(e.Labels))
		for k, v := range e.Labels {
			in.Labels[k] = v
		}
	}
	return in, nil
}

// CheckIncident runs ValidateIncident and returns a *ValidationError, or nil.
func CheckIncident(in Incident, opts Options) error {
	if v := ValidateIncident(in, opts); len(v) > 0 {
		return &ValidationError{Violations: v}
	}
	return nil
}

// ValidateIncident checks an incident built inside the core. Incident rules: the id is a
// lower-case UUID v7 (v4 is rejected), confidence is 0 to 100, there is at least one
// linked event id, each id is a lower-case UUID v4 or v7 and appears once, the narrative
// is at most MaxSummaryLen bytes, and modules are names without duplicates. It then
// applies every Validate rule to the event form (subject, labels, secret and control
// character screen, time window, size). Unlike an event from outside, an incident may
// have any module list, but its event form is always source "correlation".
func ValidateIncident(in Incident, opts Options) []Violation {
	var c collector
	c.pattern("id", in.ID, reUUIDv7, 36, "a lower-case UUID of version 7")
	if in.Confidence < 0 || in.Confidence > 100 {
		c.add("confidence", CodeInvalidFormat, "must be between 0 and 100")
	}
	if in.Narrative != "" {
		c.text("narrative", in.Narrative, MaxSummaryLen)
	}

	if len(in.EventIDs) == 0 {
		c.add("event_ids", CodeRequired, "at least one linked event id is required")
	}
	if in.EventsTotal != 0 && in.EventsTotal < len(in.EventIDs) {
		c.add("events_total", CodeInvalidFormat, "smaller than the number of event ids")
	}
	seen := make(map[string]struct{}, len(in.EventIDs))
	for i, id := range in.EventIDs {
		f := fmt.Sprintf("event_ids[%d]", i)
		c.pattern(f, id, reUUID, 36, "a lower-case UUID of version 4 or 7")
		if _, dup := seen[id]; dup {
			c.add(f, CodeInvalidFormat, "duplicate event id")
		}
		seen[id] = struct{}{}
	}

	if len(in.Modules) > MaxIncidentModules {
		c.add("modules", CodeTooMany, fmt.Sprintf("more than %d modules", MaxIncidentModules))
	}
	seenMod := make(map[string]struct{}, len(in.Modules))
	for i, m := range in.Modules {
		f := fmt.Sprintf("modules[%d]", i)
		c.pattern(f, m, reModule, 32, "a module name")
		if _, dup := seenMod[m]; dup {
			c.add(f, CodeInvalidFormat, "duplicate module")
		}
		seenMod[m] = struct{}{}
	}

	// The event form carries the rest. Its id, narrative and link rules are covered
	// above with incident field names, so they are not reported twice.
	ev := in.ToEvent()
	for _, v := range Validate(ev, opts) {
		if v.Field == "id" || v.Field == "evidence[0].summary" || strings.HasPrefix(v.Field, "evidence[") && strings.Contains(v.Field, ".attributes.id") {
			continue
		}
		c.v = append(c.v, v)
	}
	return c.v
}
