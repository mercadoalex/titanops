package gateway

import (
	"context"
	"errors"
	"sync"
	"time"
)

// HealthStore provides thread-safe in-memory storage for module health status.
type HealthStore struct {
	mu      sync.RWMutex
	modules []ModuleHealth
}

// NewHealthStore creates a health store initialized with the four TitanOps modules.
func NewHealthStore() *HealthStore {
	now := time.Now().UTC()
	return &HealthStore{
		modules: []ModuleHealth{
			{Module: "earthworm", Status: "operational", Since: now},
			{Module: "tlapix", Status: "operational", Since: now},
			{Module: "ebeecontrol", Status: "operational", Since: now},
			{Module: "quack", Status: "operational", Since: now},
		},
	}
}

// All returns the health status of all modules.
func (s *HealthStore) All(_ context.Context) []ModuleHealth {
	s.mu.RLock()
	defer s.mu.RUnlock()

	result := make([]ModuleHealth, len(s.modules))
	copy(result, s.modules)
	return result
}

// Update updates the status of a specific module.
func (s *HealthStore) Update(_ context.Context, module, status string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for i := range s.modules {
		if s.modules[i].Module == module {
			s.modules[i].Status = status
			s.modules[i].Since = time.Now().UTC()
			return
		}
	}
}

// ActionStore provides thread-safe in-memory storage for autonomous actions.
type ActionStore struct {
	mu      sync.RWMutex
	actions []AutonomousAction

	skipStateCheck bool // test-only: disables the pending check in Transition
}

// NewActionStore creates a new empty action store.
func NewActionStore() *ActionStore {
	return &ActionStore{
		actions: make([]AutonomousAction, 0),
	}
}

// Add records a new autonomous action.
func (s *ActionStore) Add(_ context.Context, action AutonomousAction) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.actions = append(s.actions, action)
}

// Get retrieves an action by ID.
func (s *ActionStore) Get(_ context.Context, actionID string) (AutonomousAction, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	for _, a := range s.actions {
		if a.ID == actionID {
			return a, true
		}
	}
	return AutonomousAction{}, false
}

// Recent returns the most recent actions, limited by count and optionally filtered by since time.
func (s *ActionStore) Recent(_ context.Context, limit int, since time.Time) []AutonomousAction {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var filtered []AutonomousAction
	for _, a := range s.actions {
		if !since.IsZero() && a.Timestamp.Before(since) {
			continue
		}
		filtered = append(filtered, a)
	}

	// Return the most recent entries up to limit.
	if limit > 0 && len(filtered) > limit {
		filtered = filtered[len(filtered)-limit:]
	}
	return filtered
}

// Outcomes of an action that an operator decision touches. Only "pending" can change;
// every other value is terminal and immutable.
const (
	OutcomePending  = "pending"
	OutcomeApproved = "success"
	OutcomeRejected = "rejected"
)

// Errors of the action state machine. Callers map them to a status. They never carry the id.
var (
	ErrActionNotFound   = errors.New("action not found")
	ErrActionNotPending = errors.New("action is not pending")
)

// Transition atomically moves an action from outcome from to outcome to and records the
// operator. It is a compare-and-set: it returns ErrActionNotFound for an unknown id and
// ErrActionNotPending when the current outcome is not from. On success it returns the
// action as stored before the change.
func (s *ActionStore) Transition(_ context.Context, actionID, from, to, operatorID string) (AutonomousAction, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for i := range s.actions {
		if s.actions[i].ID != actionID {
			continue
		}
		prev := s.actions[i]
		// skipStateCheck exists so tests can prove the state check bites. Production never sets it.
		if !s.skipStateCheck && prev.Outcome != from {
			return prev, ErrActionNotPending
		}
		s.actions[i].Outcome = to
		s.actions[i].OverrideBy = operatorID
		return prev, nil
	}
	return AutonomousAction{}, ErrActionNotFound
}

// OllinAIStore provides thread-safe in-memory storage for OllinAI deployment risk data and DORA metrics.
type OllinAIStore struct {
	mu          sync.RWMutex
	deployments []DeploymentRiskEntry
	doraMetrics *DORAMetrics
}

// NewOllinAIStore creates a new empty OllinAI store.
func NewOllinAIStore() *OllinAIStore {
	return &OllinAIStore{
		deployments: make([]DeploymentRiskEntry, 0),
	}
}

// AddDeployment records a new deployment risk entry.
func (s *OllinAIStore) AddDeployment(_ context.Context, entry DeploymentRiskEntry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deployments = append(s.deployments, entry)
}

// RecentDeployments returns the most recent deployment risk entries, limited by count.
func (s *OllinAIStore) RecentDeployments(_ context.Context, limit int) []DeploymentRiskEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if limit <= 0 || len(s.deployments) == 0 {
		return []DeploymentRiskEntry{}
	}

	start := 0
	if len(s.deployments) > limit {
		start = len(s.deployments) - limit
	}

	result := make([]DeploymentRiskEntry, len(s.deployments)-start)
	copy(result, s.deployments[start:])
	return result
}

// UpdateDORAMetrics replaces the current DORA metrics snapshot.
func (s *OllinAIStore) UpdateDORAMetrics(_ context.Context, metrics *DORAMetrics) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.doraMetrics = metrics
}

// GetDORAMetrics returns the current DORA metrics snapshot (may be nil).
func (s *OllinAIStore) GetDORAMetrics(_ context.Context) *DORAMetrics {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.doraMetrics
}
