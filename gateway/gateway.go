// Package gateway implements the TitanOps API gateway serving
// REST endpoints for the dashboard and platform management.
package gateway

import "net/http"

// Gateway is the main struct that wires together all gateway components.
type Gateway struct {
	health       *HealthStore
	actions      *ActionStore
	audit        *AuditStore
	overrides    *OverrideStore
	correlations *CorrelationStore
	ollinai      *OllinAIStore
	auth         *Authenticator
}

// NewGateway creates a new Gateway with initialized stores.
func NewGateway() *Gateway {
	health := NewHealthStore()
	actions := NewActionStore()
	audit := NewAuditStore()
	overrides := NewOverrideStore(audit, actions)
	correlations := NewCorrelationStore()
	ollinai := NewOllinAIStore()

	return &Gateway{
		health:       health,
		actions:      actions,
		audit:        audit,
		overrides:    overrides,
		correlations: correlations,
		ollinai:      ollinai,
	}
}

// SetAuthenticator sets the authenticator that protects every route. Call it before
// RegisterRoutes. Until it is set, every route fails closed with 503.
func (g *Gateway) SetAuthenticator(a *Authenticator) { g.auth = a }

// Protect wraps a handler so it requires at least the given role. Use it for routes
// registered outside RegisterRoutes so they follow the same authentication rules.
func (g *Gateway) Protect(min Role, h http.Handler) http.Handler {
	return g.auth.Require(min, h)
}

// RegisterRoutes registers all API endpoint handlers on the given mux.
// Reads need the viewer role; overrides need the operator role.
func (g *Gateway) RegisterRoutes(mux *http.ServeMux) {
	mux.Handle("/api/health", g.Protect(RoleViewer, http.HandlerFunc(g.handleHealth)))
	mux.Handle("/api/actions", g.Protect(RoleViewer, http.HandlerFunc(g.handleActions)))
	mux.Handle("/api/correlations", g.Protect(RoleViewer, http.HandlerFunc(g.handleCorrelations)))
	mux.Handle("/api/overrides", g.Protect(RoleOperator, http.HandlerFunc(g.handleOverrides)))
	mux.Handle("/api/audit", g.Protect(RoleViewer, http.HandlerFunc(g.handleAudit)))
	mux.Handle("/api/explain/", g.Protect(RoleViewer, http.HandlerFunc(g.handleExplain)))
	mux.Handle("/api/ollinai", g.Protect(RoleViewer, http.HandlerFunc(g.handleOllinAI)))
}

// Health returns the health store for direct access (e.g., from other services).
func (g *Gateway) Health() *HealthStore {
	return g.health
}

// Actions returns the action store for direct access.
func (g *Gateway) Actions() *ActionStore {
	return g.actions
}

// Audit returns the audit store for direct access.
func (g *Gateway) Audit() *AuditStore {
	return g.audit
}

// Overrides returns the override store for direct access.
func (g *Gateway) Overrides() *OverrideStore {
	return g.overrides
}

// Correlations returns the correlation store for direct access.
func (g *Gateway) Correlations() *CorrelationStore {
	return g.correlations
}

// OllinAI returns the OllinAI store for direct access.
func (g *Gateway) OllinAI() *OllinAIStore {
	return g.ollinai
}
