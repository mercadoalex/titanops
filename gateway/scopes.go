package gateway

// Scopes follow the resource:permission form of docs/api-standard.md section 9.
// Each /v1 route lists the scopes it needs. A caller needs all of them.
const (
	ScopeHealthRead       = "health:read"
	ScopeIncidentsRead    = "incidents:read"
	ScopeEventsRead       = "events:read"
	ScopeActionsRead      = "actions:read"
	ScopeAuditRead        = "audit:read"
	ScopeIntegrationsRead = "integrations:read"
	ScopeModulesPause     = "modules:pause"
	ScopeModulesResume    = "modules:resume"
	ScopeActionsApprove   = "actions:approve"
	ScopeActionsReject    = "actions:reject"
	ScopeActionsPropose   = "actions:propose"
	ScopeActionsUndo      = "actions:undo"
)

// viewerScopes is every read scope.
var viewerScopes = []string{
	ScopeHealthRead, ScopeIncidentsRead, ScopeEventsRead, ScopeActionsRead,
	ScopeAuditRead, ScopeIntegrationsRead,
}

// operatorScopes adds the write scopes that exist today. actions:propose and
// actions:undo are not granted to any static token: they belong to F4.
var operatorScopes = append(append([]string(nil), viewerScopes...),
	ScopeModulesPause, ScopeModulesResume, ScopeActionsApprove, ScopeActionsReject)

// ScopesFor returns the scopes a role holds. Static tokens carry a role, not scopes,
// so this table is the whole mapping until tokens can carry explicit scopes.
func ScopesFor(role Role) []string {
	switch role {
	case RoleViewer:
		return append([]string(nil), viewerScopes...)
	case RoleOperator:
		return append([]string(nil), operatorScopes...)
	default:
		return nil
	}
}

// HasScope reports whether role holds scope.
func (r Role) HasScope(scope string) bool {
	for _, s := range ScopesFor(r) {
		if s == scope {
			return true
		}
	}
	return false
}
