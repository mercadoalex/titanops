package gateway

import (
	"context"
	"sync"
	"time"
)

// AuditStore provides thread-safe in-memory storage for audit trail entries.
type AuditStore struct {
	mu      sync.RWMutex
	entries []AuditEntry
}

// NewAuditStore creates a new empty audit store.
func NewAuditStore() *AuditStore {
	return &AuditStore{
		entries: make([]AuditEntry, 0),
	}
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
	s.entries = append(s.entries, entry)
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
	s.entries = append(s.entries, entry)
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
	s.entries = append(s.entries, entry)
}

// Query returns audit entries matching the given filter.
func (s *AuditStore) Query(_ context.Context, filter AuditFilter) []AuditEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var result []AuditEntry
	for _, entry := range s.entries {
		if !filter.Since.IsZero() && entry.Timestamp.Before(filter.Since) {
			continue
		}
		if filter.Module != "" && entry.Module != filter.Module {
			continue
		}
		if filter.ActionType != "" && entry.ActionType != filter.ActionType {
			continue
		}
		result = append(result, entry)
	}
	return result
}

// All returns all audit entries.
func (s *AuditStore) All(_ context.Context) []AuditEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()

	result := make([]AuditEntry, len(s.entries))
	copy(result, s.entries)
	return result
}
