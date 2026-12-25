// Package correlation implements the cross-module event correlation engine
// that detects related signals across TitanOps modules.
package correlation

import (
	"context"
	"fmt"
	"log"
	"sort"
	"strconv"
	"sync"
	"time"

	events "github.com/mercadoalex/titanops/shared/titanops-events"
	export "github.com/mercadoalex/titanops/shared/titanops-export"
)

// ActionFailureType is the events.Event type of the internal event the engine emits when an
// auto-action fails.
const ActionFailureType = "correlation.action.failed"

// MinTrustedModules is how many distinct modules with an authenticated or internal origin a
// group needs before an auto-action may run. See the spoofing guard in Correlate.
const MinTrustedModules = 2

// EngineConfig holds the configuration for the correlation engine.
type EngineConfig struct {
	// TimeWindow is the sliding window duration for matching events.
	// Default: 120s. Valid range: 10s to 600s.
	TimeWindow time.Duration
	// ConfidenceThreshold is the minimum confidence score required to execute auto-actions.
	// Default: 80. Valid range: 1 to 100.
	ConfidenceThreshold int
	// DedupWindow is the deduplication window duration. Events with the same
	// fingerprint (module + event_type + node) within this window are collapsed.
	// Default: 0 (disabled). Typical value: 5s.
	DedupWindow time.Duration
	// AutoActions lists the configured auto-action types.
	AutoActions []AutoActionConfig
	// Events tunes events validation on every ingest path (clock, module registry, accepted
	// time window). The zero value uses the events package defaults.
	Events events.Options
	// MaxIncidents bounds how many incidents the engine keeps. When it is exceeded the oldest
	// incident is evicted and counted (EvictedIncidents). Zero uses DefaultMaxIncidents.
	MaxIncidents int
	// MaxWindowEvents bounds how many events the sliding window keeps. When it is exceeded the
	// oldest event is dropped and counted (DroppedWindowEvents). Zero uses
	// DefaultMaxWindowEvents.
	MaxWindowEvents int
}

// Default memory bounds, used when EngineConfig leaves the field at zero.
const (
	DefaultMaxIncidents    = 10000
	DefaultMaxWindowEvents = 50000
)

// AutoActionConfig defines a configurable auto-action.
type AutoActionConfig struct {
	// Type is the action type: isolate_pod, alert_operator, forensic_report.
	Type string
	// Enabled controls whether this action is active.
	Enabled bool
	// Parameters holds action-specific key-value configuration.
	Parameters map[string]string
}

// TimedEvent wraps an events.Event with metadata about when it was received.
type TimedEvent struct {
	// Event is the validated telemetry event.
	Event events.Event
	// ReceivedAt is the time the event was received by the correlation engine.
	ReceivedAt time.Time
}

// CorrelatedIncident represents a group of correlated events from multiple modules.
type CorrelatedIncident struct {
	// IncidentID is the unique identifier for this incident.
	IncidentID string
	// ContributingEvents are the events that formed this correlation.
	ContributingEvents []events.Event
	// ConfidenceScore is the calculated confidence level (0-100).
	ConfidenceScore int
	// Narrative is a human-readable description of the incident.
	Narrative string
	// MatchedAttributes lists the attribute types that matched (node, pod, namespace).
	MatchedAttributes []string
	// DetectedAt is when the correlation was detected.
	DetectedAt time.Time
	// RecommendedAction is the action to take if confidence exceeds threshold.
	RecommendedAction *AutoAction
	// ActionExecuted indicates whether the auto-action was executed.
	ActionExecuted bool
	// ActionError holds the error message if action execution failed.
	ActionError string
	// ModuleTrust records, per distinct module in ContributingEvents, the strongest trust level
	// among that module's events. It is the input of the spoofing guard.
	ModuleTrust map[string]events.TrustLevel
	// TrustedModules lists the modules that count toward the guard (strongest trust level is
	// channel_authenticated or internal), sorted.
	TrustedModules []string
}

// IncidentFilter allows filtering when retrieving incidents.
type IncidentFilter struct {
	// Since returns only incidents detected after this time.
	Since time.Time
	// MinConfidence returns only incidents with at least this confidence score.
	MinConfidence int
	// Modules filters to incidents involving these modules.
	Modules []string
}

// ConfigError is a typed error for invalid configuration.
type ConfigError struct {
	Field   string
	Value   string
	Message string
}

func (e *ConfigError) Error() string {
	return fmt.Sprintf("correlation config error: field %q (%s): %s", e.Field, e.Value, e.Message)
}

// CorrelationError is a typed error for correlation operations.
type CorrelationError struct {
	Operation string
	Cause     string
}

func (e *CorrelationError) Error() string {
	return fmt.Sprintf("correlation error in %s: %s", e.Operation, e.Cause)
}

// DefaultConfig returns the default engine configuration.
func DefaultConfig() EngineConfig {
	return EngineConfig{
		TimeWindow:          120 * time.Second,
		ConfidenceThreshold: 80,
		AutoActions: []AutoActionConfig{
			{Type: "isolate_pod", Enabled: true},
			{Type: "alert_operator", Enabled: true},
			{Type: "forensic_report", Enabled: true},
		},
	}
}

// ValidateConfig validates the engine configuration and returns an error if invalid.
func ValidateConfig(cfg EngineConfig) error {
	if cfg.TimeWindow < 10*time.Second || cfg.TimeWindow > 600*time.Second {
		return &ConfigError{
			Field:   "TimeWindow",
			Value:   cfg.TimeWindow.String(),
			Message: "must be between 10s and 600s",
		}
	}
	if cfg.ConfidenceThreshold < 1 || cfg.ConfidenceThreshold > 100 {
		return &ConfigError{
			Field:   "ConfidenceThreshold",
			Value:   fmt.Sprintf("%d", cfg.ConfidenceThreshold),
			Message: "must be between 1 and 100",
		}
	}
	if cfg.MaxIncidents < 0 {
		return &ConfigError{Field: "MaxIncidents", Value: strconv.Itoa(cfg.MaxIncidents), Message: "must not be negative"}
	}
	if cfg.MaxWindowEvents < 0 {
		return &ConfigError{Field: "MaxWindowEvents", Value: strconv.Itoa(cfg.MaxWindowEvents), Message: "must not be negative"}
	}
	return nil
}

// Engine processes events from the event bus and generates correlated incidents.
type Engine struct {
	config    EngineConfig
	events    []TimedEvent
	incidents []CorrelatedIncident
	mu        sync.RWMutex
	exporter  export.Exporter
	actions   ActionExecutor
	idGen     func() string
	dedup     *dedupCache
	opts      events.Options

	// reported maps the ID of an event that was part of a reported incident to the time it was
	// reported. An entry is pruned once the window is older than TimeWindow, which is after the
	// event itself left the window.
	reported        map[string]time.Time
	evictedIncident uint64
	droppedEvents   uint64
}

// NewEngine creates a new correlation engine with the given configuration.
// The exporter and actions parameters may be nil if not needed.
func NewEngine(cfg EngineConfig, exporter export.Exporter, actions ActionExecutor) (*Engine, error) {
	if err := ValidateConfig(cfg); err != nil {
		return nil, err
	}
	if cfg.MaxIncidents == 0 {
		cfg.MaxIncidents = DefaultMaxIncidents
	}
	if cfg.MaxWindowEvents == 0 {
		cfg.MaxWindowEvents = DefaultMaxWindowEvents
	}
	return &Engine{
		reported: make(map[string]time.Time),
		config:   cfg,
		events:   make([]TimedEvent, 0),
		exporter: exporter,
		actions:  actions,
		idGen:    events.NewUUIDv7,
		dedup:    newDedupCache(cfg.DedupWindow),
		opts:     cfg.Events,
	}, nil
}

// Ingest adds an event built inside the core to the sliding window. It accepts only events
// with trust_level internal that pass events.Check, so an event that came from outside can
// never reach the window through this entry point: external input must use IngestWire or
// IngestCloudEvent, which stamp the trust level from the sender's identity.
// If deduplication is enabled, duplicates (same module + type + node within the dedup window)
// are silently dropped. It is safe for concurrent use.
func (e *Engine) Ingest(ctx context.Context, event events.Event) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if event.TrustLevel != events.TrustInternal {
		return &CorrelationError{Operation: "ingest", Cause: "only trust_level internal events may use Ingest; use IngestWire for external input"}
	}
	if err := events.Check(event, e.opts); err != nil {
		return fmt.Errorf("correlation ingest: %w", err)
	}
	e.store(event)
	return nil
}

// IngestWire adds an event received from outside the core. It applies the sender's identity
// (which overwrites trust_level, and for an authenticated sender source.module and
// source.instance), then runs events.CheckWire, and only then stores the event. A rejected
// event changes no state. An empty Identity means the sender is unauthenticated, so the event
// is stored as TrustUnauthenticated and cannot count toward an auto-action.
func (e *Engine) IngestWire(ctx context.Context, event events.Event, id events.Identity) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	event = events.ApplyIdentity(event, id)
	if err := events.CheckWire(event, e.opts); err != nil {
		return fmt.Errorf("correlation ingest: %w", err)
	}
	e.store(event)
	return nil
}

// IngestCloudEvent parses a structured-mode CloudEvents JSON body and passes the result to
// IngestWire. Nothing in the body, including trust_level, is believed over the identity.
func (e *Engine) IngestCloudEvent(ctx context.Context, body []byte, id events.Identity) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	event, err := events.ParseCloudEvent(body)
	if err != nil {
		return fmt.Errorf("correlation ingest: %w", err)
	}
	return e.IngestWire(ctx, event, id)
}

// store appends a validated event to the window.
func (e *Engine) store(event events.Event) {
	e.mu.Lock()
	defer e.mu.Unlock()

	now := time.Now()

	// Dedup check: skip if this is a duplicate within the window.
	if e.dedup.IsDuplicate(event, now) {
		return
	}

	e.events = append(e.events, TimedEvent{
		Event:      event,
		ReceivedAt: now,
	})

	// Prune events outside the time window, then enforce the size bound.
	e.pruneEventsLocked(now)
	if over := len(e.events) - e.config.MaxWindowEvents; over > 0 {
		e.events = append([]TimedEvent(nil), e.events[over:]...)
		e.droppedEvents += uint64(over)
	}

	// Periodically prune the dedup cache too.
	e.dedup.Prune(now)
}

// Correlate analyzes the current event window and generates correlated incidents.
// It returns newly detected incidents. A group yields an incident only if it holds at least
// one event that no earlier incident reported, so calling Correlate again without new events
// returns nothing. It is safe for concurrent use.
func (e *Engine) Correlate(ctx context.Context) ([]CorrelatedIncident, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	now := time.Now()
	e.pruneEventsLocked(now)
	for id, at := range e.reported {
		if now.Sub(at) > e.config.TimeWindow {
			delete(e.reported, id)
		}
	}

	// Group events by shared attributes.
	groups := e.groupEvents()

	var newIncidents []CorrelatedIncident
	for _, group := range groups {
		// Require at least 2 distinct modules.
		modules := distinctModules(group)
		if len(modules) < 2 {
			continue
		}
		// Skip a group whose events were all reported already.
		if !e.hasUnreported(group) {
			continue
		}

		// Calculate matched attributes for this group.
		matchedAttrs := group.matchedAttributes

		// Calculate confidence score.
		score := CalculateConfidence(group.events, matchedAttrs)

		// Spoofing guard (threat model B1, B4). Only an authenticated or internal origin
		// counts. Until the ingest channel authenticates senders (F3.8), every external event
		// is unauthenticated, so external events can never trigger an auto-action today.
		moduleTrust, trusted := moduleTrustOf(group.events)
		guardOK := len(trusted) >= MinTrustedModules
		// The auto-action decision uses a score over trusted events only, so an
		// unauthenticated event cannot lift a group over the threshold. The incident keeps the
		// score over all events for display.
		actionScore := CalculateConfidence(trustedEvents(group.events), matchedAttrs)

		// Generate narrative.
		narrative := GenerateNarrative(group.events, matchedAttrs, score)
		if !guardOK {
			narrative += unauthenticatedNote
		}

		// Determine recommended action.
		var action *AutoAction
		for _, ac := range e.config.AutoActions {
			if ac.Enabled {
				action = &AutoAction{
					Type:       ac.Type,
					Parameters: ac.Parameters,
				}
				break
			}
		}

		id := e.idGen()
		if id == "" {
			return newIncidents, &CorrelationError{Operation: "correlate", Cause: "cannot generate an incident id"}
		}
		incident := CorrelatedIncident{
			IncidentID:         id,
			ContributingEvents: group.events,
			ConfidenceScore:    score,
			Narrative:          narrative,
			MatchedAttributes:  matchedAttrs,
			DetectedAt:         now,
			RecommendedAction:  action,
			ModuleTrust:        moduleTrust,
			TrustedModules:     trusted,
		}

		// Execute auto-action if confidence meets threshold and the trust guard holds.
		if guardOK && actionScore >= e.config.ConfidenceThreshold && action != nil && e.actions != nil {
			err := e.actions.Execute(ctx, *action, incident)
			if err != nil {
				incident.ActionError = err.Error()
				// Alert operator on failure.
				e.alertOperatorOnFailure(ctx, incident, err)
			} else {
				incident.ActionExecuted = true
			}
		}

		e.incidents = append(e.incidents, incident)
		if over := len(e.incidents) - e.config.MaxIncidents; over > 0 {
			e.incidents = append([]CorrelatedIncident(nil), e.incidents[over:]...)
			e.evictedIncident += uint64(over)
		}
		for _, ev := range group.events {
			e.reported[ev.ID] = now
		}
		newIncidents = append(newIncidents, incident)

		// Emit to export adapters.
		if e.exporter != nil {
			e.emitIncident(ctx, incident)
		}
	}

	return newIncidents, nil
}

// GetIncidents returns incidents matching the given filter.
func (e *Engine) GetIncidents(ctx context.Context, filter IncidentFilter) ([]CorrelatedIncident, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	e.mu.RLock()
	defer e.mu.RUnlock()

	var result []CorrelatedIncident
	for _, inc := range e.incidents {
		if !filter.Since.IsZero() && inc.DetectedAt.Before(filter.Since) {
			continue
		}
		if filter.MinConfidence > 0 && inc.ConfidenceScore < filter.MinConfidence {
			continue
		}
		if len(filter.Modules) > 0 {
			if !incidentInvolvesModules(inc, filter.Modules) {
				continue
			}
		}
		result = append(result, inc)
	}
	return result, nil
}

// ListIncidents returns up to limit incidents, newest first. A limit of zero or less returns
// all of them.
func (e *Engine) ListIncidents(ctx context.Context, limit int) ([]CorrelatedIncident, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	n := len(e.incidents)
	if limit > 0 && limit < n {
		n = limit
	}
	out := make([]CorrelatedIncident, 0, n)
	for i := len(e.incidents) - 1; i >= 0 && len(out) < n; i-- {
		out = append(out, e.incidents[i])
	}
	return out, nil
}

// EvictedIncidents returns how many incidents were evicted because of MaxIncidents.
func (e *Engine) EvictedIncidents() uint64 {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.evictedIncident
}

// DroppedWindowEvents returns how many window events were dropped because of MaxWindowEvents.
func (e *Engine) DroppedWindowEvents() uint64 {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.droppedEvents
}

// hasUnreported reports whether the group holds an event no incident has reported yet.
// Must be called with e.mu held.
func (e *Engine) hasUnreported(g eventGroup) bool {
	for _, ev := range g.events {
		if _, ok := e.reported[ev.ID]; !ok {
			return true
		}
	}
	return false
}

// pruneEventsLocked removes events outside the time window.
// Must be called with e.mu held.
func (e *Engine) pruneEventsLocked(now time.Time) {
	cutoff := now.Add(-e.config.TimeWindow)
	pruned := make([]TimedEvent, 0, len(e.events))
	for _, te := range e.events {
		if te.ReceivedAt.After(cutoff) || te.ReceivedAt.Equal(cutoff) {
			pruned = append(pruned, te)
		}
	}
	e.events = pruned
}

// eventGroup represents a group of events sharing attributes.
type eventGroup struct {
	events            []events.Event
	matchedAttributes []string
}

// groupEvents groups events by shared attributes (node, pod, namespace).
func (e *Engine) groupEvents() []eventGroup {
	// Build groups based on each shared attribute combination.
	type attrKey struct {
		node      string
		pod       string
		namespace string
	}

	groups := make(map[attrKey]*eventGroup)

	for _, te := range e.events {
		key := attrKey{
			node:      te.Event.Subject.Node,
			pod:       te.Event.Subject.Pod,
			namespace: te.Event.Subject.Namespace,
		}

		if g, ok := groups[key]; ok {
			g.events = append(g.events, te.Event)
		} else {
			// Determine which attributes are shared.
			var matched []string
			if key.node != "" {
				matched = append(matched, "node")
			}
			if key.pod != "" {
				matched = append(matched, "pod")
			}
			if key.namespace != "" {
				matched = append(matched, "namespace")
			}
			groups[key] = &eventGroup{
				events:            []events.Event{te.Event},
				matchedAttributes: matched,
			}
		}
	}

	var result []eventGroup
	for _, g := range groups {
		result = append(result, *g)
	}
	return result
}

// distinctModules returns the unique module names from a group of events.
func distinctModules(group eventGroup) []string {
	seen := make(map[string]bool)
	var modules []string
	for _, ev := range group.events {
		if !seen[ev.Source.Module] {
			seen[ev.Source.Module] = true
			modules = append(modules, ev.Source.Module)
		}
	}
	return modules
}

// incidentInvolvesModules checks if an incident has events from any of the given modules.
func incidentInvolvesModules(inc CorrelatedIncident, modules []string) bool {
	moduleSet := make(map[string]bool, len(modules))
	for _, m := range modules {
		moduleSet[m] = true
	}
	for _, ev := range inc.ContributingEvents {
		if moduleSet[ev.Source.Module] {
			return true
		}
	}
	return false
}

// trustRank orders trust levels. Unknown values rank 0.
func trustRank(t events.TrustLevel) int {
	switch t {
	case events.TrustInternal:
		return 3
	case events.TrustChannelAuthenticated:
		return 2
	case events.TrustUnauthenticated:
		return 1
	}
	return 0
}

// trustedEvents returns the events whose trust level is channel_authenticated or internal.
func trustedEvents(evs []events.Event) []events.Event {
	var out []events.Event
	for _, ev := range evs {
		if trustRank(ev.TrustLevel) >= trustRank(events.TrustChannelAuthenticated) {
			out = append(out, ev)
		}
	}
	return out
}

// moduleTrustOf returns the strongest trust level per module and the sorted list of modules
// that count for the spoofing guard (channel_authenticated or internal).
func moduleTrustOf(evs []events.Event) (map[string]events.TrustLevel, []string) {
	m := make(map[string]events.TrustLevel)
	for _, ev := range evs {
		if trustRank(ev.TrustLevel) > trustRank(m[ev.Source.Module]) {
			m[ev.Source.Module] = ev.TrustLevel
		}
	}
	var trusted []string
	for mod, tl := range m {
		if trustRank(tl) >= trustRank(events.TrustChannelAuthenticated) {
			trusted = append(trusted, mod)
		}
	}
	sort.Strings(trusted)
	return m, trusted
}

// ToIncident converts the incident to the domain events.Incident (UUID v7 id, confidence 0 to
// 100, linked event ids) and validates it with opts (opts.Now defaults to DetectedAt). It
// returns an error if the result is not valid, for example a confidence outside 0 to 100.
func (c CorrelatedIncident) ToIncident(opts events.Options) (events.Incident, error) {
	var (
		ids    []string
		seen   = make(map[string]struct{}, len(c.ContributingEvents))
		mods   []string
		sev    events.Severity
		subj   events.Subject
		hasSub bool
	)
	for _, ev := range c.ContributingEvents {
		if _, dup := seen[ev.ID]; !dup {
			seen[ev.ID] = struct{}{}
			ids = append(ids, ev.ID)
		}
		if ev.Severity.Rank() > sev.Rank() {
			sev = ev.Severity
		}
		if !hasSub {
			subj, hasSub = ev.Subject, true
		}
	}
	for mod := range c.ModuleTrust {
		mods = append(mods, mod)
	}
	if len(mods) == 0 {
		for _, ev := range c.ContributingEvents {
			if !containsString(mods, ev.Source.Module) {
				mods = append(mods, ev.Source.Module)
			}
		}
	}
	sort.Strings(mods)
	in := events.Incident{
		ID:         c.IncidentID,
		Time:       c.DetectedAt.UTC(),
		Severity:   sev,
		Confidence: c.ConfidenceScore,
		Narrative:  c.Narrative,
		Subject:    subj,
		Modules:    mods,
		EventIDs:   ids,
		Labels:     map[string]string{"trusted_modules": strconv.Itoa(len(c.TrustedModules))},
	}
	if len(ids) > events.MaxIncidentLinks {
		in.EventsTotal = len(ids)
	}
	if opts.Now.IsZero() {
		opts.Now = in.Time
	}
	if err := events.CheckIncident(in, opts); err != nil {
		return events.Incident{}, err
	}
	return in, nil
}

func containsString(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

// emitIncident sends a correlated incident as an events.Event (events.Incident.ToEvent) to the
// exporter. An incident that fails validation is dropped, never exported unvalidated.
func (e *Engine) emitIncident(ctx context.Context, incident CorrelatedIncident) {
	in, err := incident.ToIncident(e.opts)
	if err != nil {
		// Log the violation fields only (never event content), so the drop is visible.
		log.Printf("correlation: incident %s not exported, failed validation: %v", incident.IncidentID, err)
		return
	}
	// Best-effort export; don't block on failure.
	_ = e.exporter.Export(ctx, in.ToEvent())
}

// actionFailureEvent builds the internal event for a failed auto-action. The executor's error
// text is untrusted, so it is cleaned and bounded, and left out if the event does not validate.
func (e *Engine) actionFailureEvent(incident CorrelatedIncident, actionErr error, now time.Time) (events.Event, bool) {
	subj := events.Subject{Namespace: "titanops-system"}
	if len(incident.ContributingEvents) > 0 && !incident.ContributingEvents[0].Subject.IsZero() {
		subj = incident.ContributingEvents[0].Subject
	}
	actionType := ""
	if incident.RecommendedAction != nil {
		actionType = cleanText(incident.RecommendedAction.Type, 64)
	}
	build := func(summary string) events.Event {
		return events.Event{
			SchemaVersion: events.SchemaVersion,
			ID:            events.NewUUIDv7(),
			Time:          now.UTC(),
			Type:          ActionFailureType,
			Severity:      events.SeverityCritical,
			Source:        events.Source{Module: "correlation"},
			TrustLevel:    events.TrustInternal,
			Subject:       subj,
			Evidence: []events.Evidence{{
				Kind:       "action_failure",
				Summary:    summary,
				Attributes: map[string]string{"incident_id": incident.IncidentID, "action_type": actionType},
			}},
		}
	}
	opts := e.opts
	opts.Now = now
	base := fmt.Sprintf("Auto-action %s failed for an incident", actionType)
	if actionErr != nil {
		if ev := build(cleanText(base+": "+actionErr.Error(), events.MaxSummaryLen)); events.Check(ev, opts) == nil {
			return ev, true
		}
	}
	ev := build(base)
	return ev, events.Check(ev, opts) == nil
}

// alertOperatorOnFailure emits an alert when an auto-action fails.
func (e *Engine) alertOperatorOnFailure(ctx context.Context, incident CorrelatedIncident, actionErr error) {
	if e.exporter == nil {
		return
	}
	ev, ok := e.actionFailureEvent(incident, actionErr, time.Now())
	if !ok {
		return
	}
	_ = e.exporter.Export(ctx, ev)
}
