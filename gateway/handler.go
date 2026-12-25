package gateway

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// maxOverrideBodyBytes bounds the override request body.
const maxOverrideBodyBytes = 16 << 10

// handleHealth returns the health status of all TitanOps modules.
// GET /api/health
func (g *Gateway) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	if g.healthSource == nil {
		http.Error(w, "module health is not available", http.StatusServiceUnavailable)
		return
	}
	records, err := g.healthSource.ListModuleHealth(r.Context())
	if err != nil {
		http.Error(w, "module health is not available", http.StatusServiceUnavailable)
		return
	}
	modules := make([]ModuleHealth, 0, len(records))
	for _, m := range records {
		modules = append(modules, ModuleHealth{Module: m.Module, Status: legacyHealthStatus(m.State), Since: m.LastCheck})
	}
	writeJSON(w, http.StatusOK, modules)
}

// handleActions returns recent autonomous action entries.
// GET /api/actions?limit=50&since=2024-01-01T00:00:00Z
func (g *Gateway) handleActions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	limit := 50
	if l := r.URL.Query().Get("limit"); l != "" {
		if parsed, err := strconv.Atoi(l); err == nil && parsed > 0 {
			limit = parsed
		}
	}

	var since time.Time
	if s := r.URL.Query().Get("since"); s != "" {
		if parsed, err := time.Parse(time.RFC3339, s); err == nil {
			since = parsed
		}
	}

	actions := g.actions.Recent(r.Context(), limit, since)
	if actions == nil {
		actions = []AutonomousAction{}
	}
	writeJSON(w, http.StatusOK, actions)
}

// handleCorrelations returns the correlated incident timeline.
// GET /api/correlations?window=60m
func (g *Gateway) handleCorrelations(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	window := 60 * time.Minute
	if ws := r.URL.Query().Get("window"); ws != "" {
		if parsed, err := time.ParseDuration(ws); err == nil && parsed > 0 {
			window = parsed
		}
	}

	page, err := g.incidents.ListIncidents(r.Context(), IncidentQuery{After: time.Now().Add(-window), Sort: SortDetectedAtAsc})
	if err != nil {
		log.Printf("gateway: list incidents failed: %v", err)
		http.Error(w, "incident store unavailable", http.StatusServiceUnavailable)
		return
	}
	incidents := make([]CorrelatedIncident, 0, len(page.Items))
	for _, rec := range page.Items {
		incidents = append(incidents, FromIncident(rec.Incident, rec.Extra))
	}
	writeJSON(w, http.StatusOK, incidents)
}

// handleOverrides processes operator override operations.
// POST /api/overrides
func (g *Gateway) handleOverrides(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// The operator is the authenticated caller. A client-supplied operator_id is never
	// trusted: it may be omitted, and if present it must match the verified identity.
	identity, ok := IdentityFrom(r.Context())
	if !ok {
		http.Error(w, "authentication required", http.StatusUnauthorized)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxOverrideBodyBytes)
	var req OverrideRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}

	if req.OperatorID != "" && req.OperatorID != identity.ID {
		http.Error(w, "operator_id does not match the authenticated identity", http.StatusBadRequest)
		return
	}
	req.OperatorID = identity.ID

	var err error
	ctx := r.Context()

	switch req.Operation {
	case "approve":
		if req.ActionID == "" {
			http.Error(w, "action_id is required for approve", http.StatusBadRequest)
			return
		}
		err = g.overrides.Decide(ctx, req.ActionID, req.OperatorID, "approve", LegacyOverrideReasoning, nil)
	case "reject":
		if req.ActionID == "" {
			http.Error(w, "action_id is required for reject", http.StatusBadRequest)
			return
		}
		err = g.overrides.Decide(ctx, req.ActionID, req.OperatorID, "reject", LegacyOverrideReasoning, nil)
	case "pause":
		if req.ModuleID == "" {
			http.Error(w, "module_id is required for pause", http.StatusBadRequest)
			return
		}
		err = g.overrides.PauseModule(ctx, req.ModuleID, req.OperatorID)
	case "resume":
		if req.ModuleID == "" {
			http.Error(w, "module_id is required for resume", http.StatusBadRequest)
			return
		}
		err = g.overrides.ResumeModule(ctx, req.ModuleID, req.OperatorID)
	default:
		http.Error(w, "invalid operation: must be approve, reject, pause, or resume", http.StatusBadRequest)
		return
	}

	if errors.Is(err, ErrActionNotPending) {
		http.Error(w, "action was already decided and cannot change", http.StatusConflict)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{
		"status":    "ok",
		"operation": req.Operation,
	})
}

// handleAudit returns audit entries with optional filtering.
// GET /api/audit?since=2024-01-01T00:00:00Z&module=earthworm&action_type=approve
func (g *Gateway) handleAudit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	filter := AuditFilter{}

	if s := r.URL.Query().Get("since"); s != "" {
		if parsed, err := time.Parse(time.RFC3339, s); err == nil {
			filter.Since = parsed
		}
	}
	if m := r.URL.Query().Get("module"); m != "" {
		filter.Module = m
	}
	if a := r.URL.Query().Get("action_type"); a != "" {
		filter.ActionType = a
	}

	entries := g.audit.Query(r.Context(), filter)
	if entries == nil {
		entries = []AuditEntry{}
	}
	writeJSON(w, http.StatusOK, entries)
}

// handleOllinAI returns OllinAI deployment risk and DORA metrics data.
// GET /api/ollinai
func (g *Gateway) handleOllinAI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	deployments := g.ollinai.RecentDeployments(r.Context(), 10)
	doraMetrics := g.ollinai.GetDORAMetrics(r.Context())

	resp := OllinAIResponse{
		RecentDeployments: deployments,
		DORAMetrics:       doraMetrics,
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleExplain returns explainability details for a specific action.
// GET /api/explain/{actionID}
func (g *Gateway) handleExplain(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// Extract actionID from the URL path.
	path := r.URL.Path
	prefix := "/api/explain/"
	if !strings.HasPrefix(path, prefix) {
		http.Error(w, "invalid path", http.StatusBadRequest)
		return
	}
	actionID := strings.TrimPrefix(path, prefix)
	if actionID == "" {
		http.Error(w, "action ID is required", http.StatusBadRequest)
		return
	}

	action, ok := g.actions.Get(r.Context(), actionID)
	if !ok {
		http.Error(w, "action not found", http.StatusNotFound)
		return
	}

	// Return explainability details including confidence and reasoning chain.
	response := map[string]interface{}{
		"action_id":  action.ID,
		"module":     action.Module,
		"confidence": action.Confidence,
		"reasoning":  action.Reasoning,
		"outcome":    action.Outcome,
		"timestamp":  action.Timestamp,
	}
	writeJSON(w, http.StatusOK, response)
}

// writeJSON writes a JSON response with the given status code.
func writeJSON(w http.ResponseWriter, status int, data interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}
