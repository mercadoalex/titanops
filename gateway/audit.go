package gateway

import (
	"container/list"
	"context"
	"fmt"
	"sync"
	"time"
)

// Audit store bounds. The store is in memory, capped and not persistent: entries are lost
// on restart. The persistent, hash-chained audit store is F3.6/F3.7.
const (
	// DefaultAuditCapacity is the most entries the store holds, including the eviction marker.
	DefaultAuditCapacity = 100000
	// minAuditCapacity keeps the denied sub-cap and the marker meaningful.
	minAuditCapacity = 8
	// AuditEvictedAction and AuditEvictedOutcome identify the marker entry.
	AuditEvictedAction  = "audit_evicted"
	AuditEvictedOutcome = "evicted"
	auditEvictedHeader  = "X-Audit-Evicted-Total"
)

// auditNode is one stored entry. It sits in the ordered list of all entries and in either
// the denied list or the other list, so that every eviction is O(1).
type auditNode struct {
	entry   AuditEntry
	denied  bool
	control bool
	all     *list.Element
	class   *list.Element
}

// AuditStore provides thread-safe in-memory storage for audit trail entries.
//
// Retention policy. At most capacity entries are held, one slot of which is reserved for
// a single eviction marker once anything was evicted. Entries with outcome "denied" may
// use at most a quarter of the real slots. When that share is exceeded, or when the store
// is full and a denied entry exists, the oldest denied entry goes first, so a flood of
// denied writes cannot push out approvals, rejections, pauses, resumes or autonomous
// actions. Only when no denied entry is left does the oldest other entry go.
//
// Eviction is visible: Evicted counts every evicted entry and the marker entry
// (ActionType "audit_evicted", Outcome "evicted") is returned first by Query and All. The
// marker is updated in place, never appended per eviction.
type AuditStore struct {
	mu           sync.RWMutex
	all          *list.List // *auditNode, oldest first
	denied       *list.List // *auditNode of denied entries, oldest first
	control      *list.List // *auditNode of pause and resume entries, oldest first
	other        *list.List // *auditNode of every other entry, oldest first
	capacity     int        // real slots are capacity-1
	evicted      uint64
	nextSeq      uint64    // last sequence number handed out, never reused
	firstEvictTS time.Time // timestamp of the first evicted entry, fixed once set

	// skipCap and skipDeniedFirst disable a guard. Test-only, to prove each one bites.
	skipCap         bool
	skipDeniedFirst bool
	skipControlCap  bool
}

// AuditOption configures NewAuditStore.
type AuditOption func(*AuditStore)

// WithAuditCapacity sets the entry cap. Values below the minimum use the minimum.
func WithAuditCapacity(n int) AuditOption {
	return func(s *AuditStore) {
		if n < minAuditCapacity {
			n = minAuditCapacity
		}
		s.capacity = n
	}
}

// NewAuditStore creates a new empty audit store.
func NewAuditStore(opts ...AuditOption) *AuditStore {
	s := &AuditStore{all: list.New(), denied: list.New(), control: list.New(), other: list.New(), capacity: DefaultAuditCapacity}
	for _, o := range opts {
		o(s)
	}
	return s
}

func (s *AuditStore) realCap() int   { return s.capacity - 1 }
func (s *AuditStore) deniedCap() int { return max(1, s.realCap()/4) }

// controlCap is the share of real slots that pause and resume entries may use before
// their own oldest entries go, so a pause/resume flood cannot evict approvals.
func (s *AuditStore) controlCap() int { return max(1, s.realCap()/4) }

// isControl reports whether an entry is a pause or resume record.
func isControl(e AuditEntry) bool {
	return e.Outcome == "paused" || e.Outcome == "resumed"
}

// Evicted returns the number of entries evicted since start. It never decreases.
func (s *AuditStore) Evicted() uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.evicted
}

// Capacity returns the entry cap.
func (s *AuditStore) Capacity() int { return s.capacity }

func (s *AuditStore) evict(l *list.List) {
	n := l.Remove(l.Front()).(*auditNode)
	s.all.Remove(n.all)
	if s.evicted == 0 {
		s.firstEvictTS = n.entry.Timestamp
	}
	s.evicted++
}

// add appends an entry and enforces the bounds. The caller holds the write lock. The
// entry gets the next sequence number, which stays with it until it is evicted.
func (s *AuditStore) add(e AuditEntry, denied bool) {
	s.nextSeq++
	e.Seq = s.nextSeq
	n := &auditNode{entry: e, denied: denied, control: !denied && isControl(e)}
	n.all = s.all.PushBack(n)
	switch {
	case n.denied:
		n.class = s.denied.PushBack(n)
	case n.control && !s.skipControlCap:
		n.class = s.control.PushBack(n)
	default:
		n.class = s.other.PushBack(n)
	}
	if s.skipCap {
		return
	}
	for !s.skipDeniedFirst && s.denied.Len() > s.deniedCap() {
		s.evict(s.denied)
	}
	for !s.skipControlCap && s.control.Len() > s.controlCap() {
		s.evict(s.control)
	}
	// Full: denied first, then pause and resume, then the rest, oldest first.
	for s.all.Len() > s.realCap() {
		switch {
		case s.denied.Len() > 0 && !s.skipDeniedFirst:
			s.evict(s.denied)
		case s.control.Len() > 0:
			s.evict(s.control)
		case s.other.Len() > 0:
			s.evict(s.other)
		default:
			s.evict(s.denied)
		}
	}
}

// marker returns the eviction marker, or false when nothing was evicted. It has Seq 0 and
// the timestamp of the first entry ever evicted, both fixed, so its pagination position
// does not move when more entries are evicted.
func (s *AuditStore) marker() (AuditEntry, bool) {
	if s.evicted == 0 {
		return AuditEntry{}, false
	}
	return AuditEntry{
		Timestamp:  s.firstEvictTS,
		ActionType: AuditEvictedAction,
		Reasoning:  fmt.Sprintf("%d older audit entries were evicted because the in-memory audit store is capped at %d entries", s.evicted, s.capacity),
		Outcome:    AuditEvictedOutcome,
	}, true
}

// RecordAction records an autonomous action in the audit trail.
func (s *AuditStore) RecordAction(_ context.Context, action AutonomousAction) {
	entry := AuditEntry{
		Timestamp:    action.Timestamp,
		Module:       action.Module,
		ActionType:   action.ActionType,
		TriggerEvent: action.Reasoning.Observation,
		Confidence:   action.Confidence,
		Reasoning:    action.Reasoning.Analysis,
		Outcome:      action.Outcome,
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.add(entry, false)
}

// RecordOverride records an operator override in the audit trail.
func (s *AuditStore) RecordOverride(ctx context.Context, req OverrideRequest, outcome string) {
	s.RecordOverrideNote(ctx, req, outcome, "operator override")
}

// RecordOverrideNote records an operator override with a specific reasoning text. The
// legacy /api/overrides route uses it to mark decisions made without If-Match.
func (s *AuditStore) RecordOverrideNote(_ context.Context, req OverrideRequest, outcome, reasoning string) {
	entry := AuditEntry{
		Timestamp:  time.Now().UTC(),
		Module:     req.ModuleID,
		ActionType: req.Operation,
		Confidence: 0,
		Reasoning:  reasoning,
		Outcome:    outcome,
		OperatorID: req.OperatorID,
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.add(entry, false)
}

// OutcomeDenied is the outcome of a write that an authenticated caller was not allowed to make.
const OutcomeDenied = "denied"

// RecordDenied records a write denied for lack of scope (docs/api-standard.md section 15).
// identity is the token id from the configuration. It is never the token. scope is the
// scope the route needs, action the route's operation id, module the module the route
// targets or "".
func (s *AuditStore) RecordDenied(_ context.Context, identity, scope, action, module, requestID string) {
	entry := AuditEntry{
		Timestamp:  time.Now().UTC(),
		Module:     module,
		ActionType: action,
		Reasoning:  "denied: missing scope " + scope,
		Outcome:    OutcomeDenied,
		OperatorID: identity,
		RequestID:  requestID,
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.add(entry, true)
}

// Query returns audit entries matching the given filter, oldest first. When entries were
// evicted the first element is the eviction marker, if it matches the filter.
func (s *AuditStore) Query(_ context.Context, filter AuditFilter) []AuditEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()

	match := func(entry AuditEntry) bool {
		if !filter.Since.IsZero() && entry.Timestamp.Before(filter.Since) {
			return false
		}
		if filter.Module != "" && entry.Module != filter.Module {
			return false
		}
		if filter.ActionType != "" && entry.ActionType != filter.ActionType {
			return false
		}
		return true
	}
	var result []AuditEntry
	if m, ok := s.marker(); ok && match(m) {
		result = append(result, m)
	}
	for el := s.all.Front(); el != nil; el = el.Next() {
		if entry := el.Value.(*auditNode).entry; match(entry) {
			result = append(result, entry)
		}
	}
	return result
}

// All returns all audit entries, with the eviction marker first when entries were evicted.
func (s *AuditStore) All(_ context.Context) []AuditEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()

	result := make([]AuditEntry, 0, s.all.Len()+1)
	if m, ok := s.marker(); ok {
		result = append(result, m)
	}
	for el := s.all.Front(); el != nil; el = el.Next() {
		result = append(result, el.Value.(*auditNode).entry)
	}
	return result
}
