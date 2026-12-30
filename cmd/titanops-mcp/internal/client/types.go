package client

// The structs mirror the schemas of api/openapi/titanops-v1.yaml. Unknown fields are
// tolerated on decode (a newer gateway may add some). The conformance test checks that
// every json name here exists in the spec and every required property of the spec exists
// here. Every string is untrusted: the server sanitizes it before output.

// PlatformInfo is GET /v1/info.
type PlatformInfo struct {
	Platform   string          `json:"platform"`
	Version    string          `json:"version"`
	Cluster    string          `json:"cluster"`
	Components map[string]bool `json:"components"`
}

// ComponentHealth is the health of one component of a module.
type ComponentHealth struct {
	State   string `json:"state"`
	Message string `json:"message,omitempty"`
}

// ModuleHealth is the health of one module.
type ModuleHealth struct {
	Module     string                     `json:"module"`
	State      string                     `json:"state"`
	Message    string                     `json:"message,omitempty"`
	Components map[string]ComponentHealth `json:"components,omitempty"`
	LastCheck  string                     `json:"last_check"`
}

// ModuleHealthList is GET /v1/modules/health.
type ModuleHealthList struct {
	Items []ModuleHealth `json:"items"`
}

// Incident is one correlated incident.
type Incident struct {
	ID                string   `json:"id"`
	Modules           []string `json:"modules"`
	Confidence        int      `json:"confidence"`
	Narrative         string   `json:"narrative"`
	MatchedAttributes []string `json:"matched_attributes"`
	DetectedAt        string   `json:"detected_at"`
	ActionTaken       bool     `json:"action_taken"`
	ActionOutcome     string   `json:"action_outcome,omitempty"`
	EventIDs          []string `json:"event_ids,omitempty"`
}

// IncidentPage is GET /v1/incidents.
type IncidentPage struct {
	Items      []Incident `json:"items"`
	NextCursor string     `json:"next_cursor,omitempty"`
}

// ReasoningChain is the reasoning of an action.
type ReasoningChain struct {
	Observation  string   `json:"observation"`
	Analysis     string   `json:"analysis"`
	Action       string   `json:"action"`
	Alternatives []string `json:"alternatives,omitempty"`
}

// Action is one autonomous action.
type Action struct {
	ID         string         `json:"id"`
	Module     string         `json:"module"`
	ActionType string         `json:"action_type"`
	Confidence int            `json:"confidence"`
	Reasoning  ReasoningChain `json:"reasoning"`
	Outcome    string         `json:"outcome"`
	Time       string         `json:"time"`
	OverrideBy string         `json:"override_by,omitempty"`
	ProposedBy string         `json:"proposed_by,omitempty"`
	ExpiresAt  string         `json:"expires_at,omitempty"`
}

// ActionPage is GET /v1/actions.
type ActionPage struct {
	Items      []Action `json:"items"`
	NextCursor string   `json:"next_cursor,omitempty"`
}

// ActionExplanation is GET /v1/actions/{action_id}/explanation.
type ActionExplanation struct {
	ActionID   string         `json:"action_id"`
	Module     string         `json:"module"`
	Confidence int            `json:"confidence"`
	Reasoning  ReasoningChain `json:"reasoning"`
	Outcome    string         `json:"outcome"`
	Timestamp  string         `json:"timestamp"`
}

// AuditEntry is one audit trail entry.
type AuditEntry struct {
	ID             string `json:"id,omitempty"`
	Time           string `json:"time"`
	Module         string `json:"module"`
	ActionType     string `json:"action_type"`
	TriggerEvent   string `json:"trigger_event,omitempty"`
	Confidence     *int   `json:"confidence,omitempty"`
	Reasoning      string `json:"reasoning,omitempty"`
	Outcome        string `json:"outcome"`
	Identity       string `json:"identity,omitempty"`
	IdentityKind   string `json:"identity_kind,omitempty"`
	ScopeUsed      string `json:"scope_used,omitempty"`
	RequestID      string `json:"request_id,omitempty"`
	TriggerEventID string `json:"trigger_event_id,omitempty"`
	PrevHash       string `json:"prev_hash,omitempty"`
	Hash           string `json:"hash,omitempty"`
}

// AuditEntryPage is GET /v1/audit-entries.
type AuditEntryPage struct {
	Items      []AuditEntry `json:"items"`
	NextCursor string       `json:"next_cursor,omitempty"`
}

// DeploymentRiskEntry is one deployment risk score.
type DeploymentRiskEntry struct {
	Service     string   `json:"service"`
	CommitSHA   string   `json:"commit_sha"`
	Deployer    string   `json:"deployer"`
	RiskScore   int      `json:"risk_score"`
	RiskFactors []string `json:"risk_factors"`
	Time        string   `json:"time"`
}

// DORAMetrics are the DORA metrics of OllinAI.
type DORAMetrics struct {
	DeploymentFrequency float64 `json:"deployment_frequency"`
	LeadTimeForChanges  float64 `json:"lead_time_for_changes"`
	ChangeFailureRate   float64 `json:"change_failure_rate"`
	MeanTimeToRecovery  float64 `json:"mean_time_to_recovery"`
	UpdatedAt           string  `json:"updated_at"`
}

// OllinAISummary is GET /v1/integrations/ollinai. The contract is provisional (F2.5).
type OllinAISummary struct {
	RecentDeployments []DeploymentRiskEntry `json:"recent_deployments"`
	DORAMetrics       *DORAMetrics          `json:"dora_metrics"`
}
