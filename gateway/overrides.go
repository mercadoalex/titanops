package gateway

import (
	"context"
	"sync"
)

// OverrideStore manages operator override state and paused modules.
type OverrideStore struct {
	mu            sync.RWMutex
	pausedModules map[string]string // module ID → operator ID who paused it
	audit         *AuditStore
	actions       *ActionStore
	decideMu      sync.Mutex // serializes check-then-change of approve and reject on every route

	// Test-only switches, never set in production.
	skipLock      bool   // disables decideMu
	afterPrecheck func() // runs after the precheck passed, before the transition
}

// NewOverrideStore creates a new override store wired to the audit and action stores.
func NewOverrideStore(audit *AuditStore, actions *ActionStore) *OverrideStore {
	return &OverrideStore{
		pausedModules: make(map[string]string),
		audit:         audit,
		actions:       actions,
	}
}

// LegacyOverrideReasoning marks audit entries of decisions made through the legacy
// /api/overrides route, which cannot enforce If-Match (docs/api-standard.md section 9).
const LegacyOverrideReasoning = "operator override (legacy /api/overrides, no If-Match)"

// ApproveAction approves a pending action and records the override in the audit trail.
// It returns ErrActionNotFound or ErrActionNotPending and changes nothing in that case.
func (s *OverrideStore) ApproveAction(ctx context.Context, actionID, operatorID string) error {
	return s.Decide(ctx, actionID, operatorID, "approve", "operator override", nil)
}

// RejectAction cancels a pending action and records the override in the audit trail.
// It returns ErrActionNotFound or ErrActionNotPending and changes nothing in that case.
func (s *OverrideStore) RejectAction(ctx context.Context, actionID, operatorID string) error {
	return s.Decide(ctx, actionID, operatorID, "reject", "operator override", nil)
}

// Decide runs approve or reject under the decide lock that the v1 and the legacy routes
// share. precheck, when not nil, sees the current action under that lock and can refuse
// the decision (for the If-Match check). The audit entry is written only after a
// successful transition. operation is "approve" or "reject".
func (s *OverrideStore) Decide(ctx context.Context, actionID, operatorID, operation, reasoning string, precheck func(AutonomousAction) error) error {
	// skipLock exists so tests can prove the shared lock bites. Production never sets it.
	if !s.skipLock {
		s.decideMu.Lock()
		defer s.decideMu.Unlock()
	}
	cur, ok := s.actions.Get(ctx, actionID)
	if !ok {
		return ErrActionNotFound
	}
	if precheck != nil {
		if err := precheck(cur); err != nil {
			return err
		}
	}
	if s.afterPrecheck != nil {
		s.afterPrecheck()
	}
	to, auditOutcome := OutcomeApproved, "approved"
	if operation == "reject" {
		to, auditOutcome = OutcomeRejected, "rejected"
	}
	if _, err := s.actions.Transition(ctx, actionID, OutcomePending, to, operatorID); err != nil {
		return err
	}
	s.audit.RecordOverrideNote(ctx, OverrideRequest{
		ActionID:   actionID,
		ModuleID:   cur.Module,
		Operation:  operation,
		OperatorID: operatorID,
	}, auditOutcome, reasoning)
	return nil
}

// PauseModule prevents autonomous actions for the specified module until resumed.
func (s *OverrideStore) PauseModule(ctx context.Context, moduleID, operatorID string) error {
	s.mu.Lock()
	s.pausedModules[moduleID] = operatorID
	s.mu.Unlock()

	req := OverrideRequest{
		ModuleID:   moduleID,
		Operation:  "pause",
		OperatorID: operatorID,
	}
	s.audit.RecordOverride(ctx, req, "paused")
	return nil
}

// ResumeModule re-enables autonomous actions for the specified module.
func (s *OverrideStore) ResumeModule(ctx context.Context, moduleID, operatorID string) error {
	s.mu.Lock()
	delete(s.pausedModules, moduleID)
	s.mu.Unlock()

	req := OverrideRequest{
		ModuleID:   moduleID,
		Operation:  "resume",
		OperatorID: operatorID,
	}
	s.audit.RecordOverride(ctx, req, "resumed")
	return nil
}

// IsModulePaused returns true if the specified module is currently paused.
func (s *OverrideStore) IsModulePaused(_ context.Context, moduleID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, paused := s.pausedModules[moduleID]
	return paused
}

// PausedBy returns the identity that paused the module, and whether it is paused.
func (s *OverrideStore) PausedBy(_ context.Context, moduleID string) (string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	by, paused := s.pausedModules[moduleID]
	return by, paused
}
