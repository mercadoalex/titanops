package gateway

import "time"

// ModuleHealth represents the health status of a single TitanOps module.
type ModuleHealth struct {
	Module string    `json:"module"`
	Status string    `json:"status"` // operational, degraded, unavailable (mapped from the source state)
	Since  time.Time `json:"since"`
}

// AutonomousAction represents an autonomous action taken by a module.
type AutonomousAction struct {
	ID         string         `json:"id"`
	Module     string         `json:"module"`
	ActionType string         `json:"action_type"`
	Confidence float64        `json:"confidence"`
	Reasoning  ReasoningChain `json:"reasoning"`
	// Outcome is one of success, failed, rejected, paused or pending. "pending" means the
	// action awaits a human decision: producers must emit it for such actions, because
	// approve and reject (POST /v1/actions/{id}/approve, /reject and the legacy
	// /api/overrides) answer 409 on any other outcome. F4 wires the producer.
	Outcome    string    `json:"outcome"`
	Timestamp  time.Time `json:"timestamp"`
	OverrideBy string    `json:"override_by,omitempty"`
}

// ReasoningChain provides explainability details for an autonomous action.
type ReasoningChain struct {
	Observation  string   `json:"observation"`
	Analysis     string   `json:"analysis"`
	Action       string   `json:"action"`
	Alternatives []string `json:"alternatives,omitempty"`
}

// AuditEntry records an action or override in the audit trail.
type AuditEntry struct {
	Timestamp    time.Time `json:"timestamp"`
	Module       string    `json:"module"`
	ActionType   string    `json:"action_type"`
	TriggerEvent string    `json:"trigger_event"`
	Confidence   float64   `json:"confidence"`
	Reasoning    string    `json:"reasoning"`
	Outcome      string    `json:"outcome"`
	OperatorID   string    `json:"operator_id,omitempty"`
	// RequestID is kept out of the legacy /api/audit JSON (json:"-") so its output does
	// not change. /v1/audit-entries projects it.
	RequestID string `json:"-"`
	// Seq is set by the AuditStore: a monotonic number that survives eviction of other
	// entries. The eviction marker has Seq 0. It is not serialized.
	Seq uint64 `json:"-"`
}

// AuditFilter allows filtering audit trail queries.
type AuditFilter struct {
	Since      time.Time `json:"since,omitempty"`
	Module     string    `json:"module,omitempty"`
	ActionType string    `json:"action_type,omitempty"`
}

// OverrideRequest represents an operator override operation.
type OverrideRequest struct {
	ActionID   string `json:"action_id"`
	ModuleID   string `json:"module_id"`
	Operation  string `json:"operation"` // approve, reject, pause, resume
	OperatorID string `json:"operator_id"`
}

// DeploymentRiskEntry represents a single deployment risk assessment from OllinAI.
type DeploymentRiskEntry struct {
	Service     string   `json:"service"`
	CommitSHA   string   `json:"commit_sha"`
	Deployer    string   `json:"deployer"`
	RiskScore   int      `json:"risk_score"`
	RiskFactors []string `json:"risk_factors"`
	Timestamp   string   `json:"timestamp"`
}

// DORAMetrics represents the current DORA metrics from OllinAI.
type DORAMetrics struct {
	DeploymentFrequency float64 `json:"deployment_frequency"`
	LeadTimeForChanges  float64 `json:"lead_time_for_changes"`
	ChangeFailureRate   float64 `json:"change_failure_rate"`
	MeanTimeToRecovery  float64 `json:"mean_time_to_recovery"`
	UpdatedAt           string  `json:"updated_at"`
}

// OllinAIResponse is the response payload for the GET /api/ollinai endpoint.
type OllinAIResponse struct {
	RecentDeployments []DeploymentRiskEntry `json:"recent_deployments"`
	DORAMetrics       *DORAMetrics          `json:"dora_metrics"`
}

// CorrelatedIncident represents a cross-module correlated incident for the API.
type CorrelatedIncident struct {
	IncidentID    string    `json:"incident_id"`
	Modules       []string  `json:"modules"`
	Confidence    int       `json:"confidence"`
	Narrative     string    `json:"narrative"`
	MatchedAttrs  []string  `json:"matched_attributes"`
	DetectedAt    time.Time `json:"detected_at"`
	ActionTaken   bool      `json:"action_taken"`
	ActionOutcome string    `json:"action_outcome,omitempty"`
}
