package gateway

import "fmt"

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

// checkSeparationOfDuties rejects a scope set that holds both actions:propose and
// actions:approve (docs/api-standard.md section 9). The static token configuration
// carries a role, not scopes, so today it can only fail if the role table above is
// edited to break the rule. NewAuthenticator checks every role, so a bad table stops the
// gateway at start. When tokens can carry explicit scopes, call it on each token's set.
func checkSeparationOfDuties(scopes []string) error {
	var propose, approve bool
	for _, s := range scopes {
		propose = propose || s == ScopeActionsPropose
		approve = approve || s == ScopeActionsApprove
	}
	if propose && approve {
		return fmt.Errorf("a token must not hold both %s and %s", ScopeActionsPropose, ScopeActionsApprove)
	}
	return nil
}

// checkRoleScopes applies checkSeparationOfDuties to every role.
func checkRoleScopes(roles ...Role) error {
	for _, r := range roles {
		if err := checkSeparationOfDuties(ScopesFor(r)); err != nil {
			return fmt.Errorf("role %q: %w", r, err)
		}
	}
	return nil
}
