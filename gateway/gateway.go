// Package gateway implements the TitanOps API gateway serving
// REST endpoints for the dashboard and platform management.
package gateway

import (
	"context"
	"net/http"
	"os"
	"sync/atomic"
)

// Gateway is the main struct that wires together all gateway components.
type Gateway struct {
	actions      *ActionStore
	audit        *AuditStore
	overrides    *OverrideStore
	correlations *CorrelationStore
	// incidents is what /v1/incidents and /api/correlations read. It is the in-memory
	// correlations store until SetIncidentStore replaces it.
	incidents IncidentStore
	// healthSource feeds /v1/modules/health and /api/health. Nil until SetModuleHealthSource:
	// both routes then answer 503.
	healthSource ModuleHealthSource
	ollinai      *OllinAIStore
	auth         *Authenticator
	info         func(context.Context) PlatformInfo
	behindTLS    bool
	ready        atomic.Bool // GET /readyz: set by the process once it finished starting
	cursors      *cursorCodec
	cursorKeyErr error // why cursors is nil
	idem         *idempotencyStore
	// legacyOverrides re-enables the legacy POST /api/overrides handler (rollback only).
	legacyOverrides bool
	patterns        []string
}

// NewGateway creates a new Gateway with initialized stores.
func NewGateway() *Gateway {
	actions := NewActionStore()
	audit := NewAuditStore()
	overrides := NewOverrideStore(audit, actions)
	correlations := NewCorrelationStore()
	ollinai := NewOllinAIStore()

	cursorKey := []byte(os.Getenv(EnvCursorKey))

	return &Gateway{
		actions:         actions,
		audit:           audit,
		overrides:       overrides,
		correlations:    correlations,
		incidents:       correlations,
		ollinai:         ollinai,
		behindTLS:       os.Getenv(EnvBehindTLSProxy) == "true",
		cursors:         newCursorCodec(cursorKey),
		cursorKeyErr:    ValidateCursorKey(cursorKey),
		idem:            newIdempotencyStore(idempotencyMaxEntries, idempotencyTTL),
		legacyOverrides: os.Getenv(EnvLegacyOverrides) == "enabled",
	}
}

// SetAuthenticator sets the authenticator that protects every route. Call it before
// RegisterRoutes. Until it is set, every route fails closed with 503.
func (g *Gateway) SetAuthenticator(a *Authenticator) { g.auth = a }

// SetIncidentStore sets the store the incident routes read. Call it before RegisterRoutes.
// A nil store is ignored. The in-memory Correlations() store stays available for tests.
func (g *Gateway) SetIncidentStore(s IncidentStore) {
	if s != nil {
		g.incidents = s
	}
}

// SetModuleHealthSource sets the source of module health. Call it before RegisterRoutes.
// Until it is set, /v1/modules/health answers 503 not_ready and /api/health answers 503.
// The gateway never makes up module health. A nil source is ignored.
func (g *Gateway) SetModuleHealthSource(s ModuleHealthSource) {
	if s != nil {
		g.healthSource = s
	}
}

// Protect wraps a handler so it requires at least the given role. Use it for routes
// registered outside RegisterRoutes so they follow the same authentication rules.
func (g *Gateway) Protect(min Role, h http.Handler) http.Handler {
	return g.auth.Require(min, h)
}

// handle registers a route and records its pattern, so tests can compare the routes
// of the mux with the OpenAPI file.
func (g *Gateway) handle(mux *http.ServeMux, pattern string, h http.Handler) {
	g.patterns = append(g.patterns, pattern)
	mux.Handle(pattern, h)
}

// Patterns returns every mux pattern RegisterRoutes registered.
func (g *Gateway) Patterns() []string { return append([]string(nil), g.patterns...) }

// RegisterRoutes registers all API endpoint handlers on the given mux: the /v1 routes
// (api/openapi/titanops-v1.yaml) and the legacy /api/* aliases.
//
// /v1 routes are authorized per scope (docs/gateway-auth.md maps roles to scopes) and
// answer with application/problem+json. Planned routes answer 501. A /v1 path that is
// not in the table answers 404. The legacy routes keep their roles, bodies and plain
// text errors, and add Deprecation, Sunset and Link headers. The exception is POST /api/overrides,
// which answers 410 Gone as problem+json after the role check (unless the rollback flag is set).
func (g *Gateway) RegisterRoutes(mux *http.ServeMux) {
	for _, gr := range v1Groups() {
		g.handle(mux, gr.Path, gr.chain(g))
	}
	g.handle(mux, "/v1/", g.v1NotFound())

	overridesHandler := g.handleLegacyOverridesGone
	if g.legacyOverrides {
		overridesHandler = g.handleOverrides
	}
	legacy := map[string]http.HandlerFunc{
		"/api/health":       g.handleHealth,
		"/api/actions":      g.handleActions,
		"/api/correlations": g.handleCorrelations,
		"/api/overrides":    overridesHandler,
		"/api/audit":        g.handleAudit,
		"/api/explain/":     g.handleExplain,
		"/api/ollinai":      g.handleOllinAI,
	}
	for _, lr := range legacyRoutes {
		g.handle(mux, lr.Path, g.legacyBase(lr.Successor, g.Protect(lr.Min, legacy[lr.Path])))
	}
}

// LegacyOverridesEnabled reports whether the rollback flag EnvLegacyOverrides is on.
func (g *Gateway) LegacyOverridesEnabled() bool { return g.legacyOverrides }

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
