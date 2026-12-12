package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

// ---- separation of duties (docs/api-standard.md section 9) ----

func TestSeparationOfDuties(t *testing.T) {
	if err := checkSeparationOfDuties([]string{ScopeActionsPropose, ScopeActionsApprove}); err == nil {
		t.Error("a set with propose and approve was accepted")
	}
	for _, ok := range [][]string{{ScopeActionsPropose}, {ScopeActionsApprove}, {ScopeActionsPropose, ScopeActionsReject}, nil} {
		if err := checkSeparationOfDuties(ok); err != nil {
			t.Errorf("%v rejected: %v", ok, err)
		}
	}
	if err := checkRoleScopes(RoleViewer, RoleOperator); err != nil {
		t.Errorf("the shipped roles break the rule: %v", err)
	}
}

// TestSeparationOfDutiesStopsTheGateway edits the role table so an operator holds both
// scopes. NewAuthenticator must then refuse to build. It restores the table afterwards.
func TestSeparationOfDutiesStopsTheGateway(t *testing.T) {
	saved := operatorScopes
	defer func() { operatorScopes = saved }()
	operatorScopes = append(append([]string(nil), saved...), ScopeActionsPropose)
	_, err := NewAuthenticator([]TokenEntry{{ID: "a", Role: RoleOperator, SHA256: hashOf("x")}})
	if err == nil || !strings.Contains(err.Error(), ScopeActionsPropose) {
		t.Fatalf("NewAuthenticator accepted a role that holds propose and approve: %v", err)
	}
}

// ---- audit of denied writes (docs/api-standard.md section 15) ----

var deniedWrites = []struct{ method, path, scope, verb string }{
	{"POST", "/v1/modules/earthworm/pause", ScopeModulesPause, "pause"},
	{"POST", "/v1/modules/earthworm/resume", ScopeModulesResume, "resume"},
	{"POST", "/v1/actions/act-2/approve", ScopeActionsApprove, "approve"},
	{"POST", "/v1/actions/act-2/reject", ScopeActionsReject, "reject"},
}

func deniedEntries(gw *Gateway) []AuditEntry {
	var out []AuditEntry
	for _, e := range gw.audit.All(context.Background()) {
		if e.Outcome == OutcomeDenied {
			out = append(out, e)
		}
	}
	return out
}

// checkDeniedWritesAreAudited makes a viewer call every write route and checks that each
// 403 left exactly one entry with identity, outcome, request id, module and no token.
func checkDeniedWritesAreAudited(r reporter, gw *Gateway, mux http.Handler) {
	before := len(deniedEntries(gw))
	for i, w := range deniedWrites {
		rec := send(mux, w.method, w.path, "viewer-vic", "", nil)
		if rec.Code != http.StatusForbidden {
			r.Errorf("%s %s as viewer: status %d, want 403", w.method, w.path, rec.Code)
			continue
		}
		got := deniedEntries(gw)
		if len(got) != before+i+1 {
			r.Errorf("%s %s: %d denied entries, want %d", w.method, w.path, len(got), before+i+1)
			continue
		}
		e := got[len(got)-1]
		wantModule := map[string]string{"act-2": "tlapix", "earthworm": "earthworm"}[strings.Split(w.path, "/")[3]]
		switch {
		case e.OperatorID != "viewer-vic":
			r.Errorf("%s: identity %q", w.path, e.OperatorID)
		case e.ActionType != w.verb:
			r.Errorf("%s: action_type %q, want %q", w.path, e.ActionType, w.verb)
		case e.Module != wantModule:
			r.Errorf("%s: module %q, want %q", w.path, e.Module, wantModule)
		case e.RequestID == "" || e.RequestID != rec.Header().Get("X-Request-Id"):
			r.Errorf("%s: request id %q, header %q", w.path, e.RequestID, rec.Header().Get("X-Request-Id"))
		case !strings.Contains(e.Reasoning, w.scope):
			r.Errorf("%s: reasoning %q does not name the scope", w.path, e.Reasoning)
		}
		raw, _ := json.Marshal(e)
		if strings.Contains(string(raw), "tok-viewer-vic") || strings.Contains(e.Reasoning, "Bearer") {
			r.Errorf("%s: the audit entry holds the token", w.path)
		}
	}
}

func TestDeniedWritesAreAudited(t *testing.T) {
	gw, mux := seededGateway(t)
	c := &collector{}
	checkDeniedWritesAreAudited(c, gw, mux)
	for _, m := range c.msgs {
		t.Error(m)
	}

	// /v1/audit-entries shows identity, outcome and request id.
	rec := send(mux, "GET", "/v1/audit-entries?page_size=200", "viewer-vic", "", nil)
	var body struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, it := range body.Items {
		if it["outcome"] == "denied" {
			n++
			if it["identity"] != "viewer-vic" || it["request_id"] == nil || it["request_id"] == "" {
				t.Errorf("denied entry misses identity or request_id: %v", it)
			}
		}
	}
	if n != len(deniedWrites) {
		t.Errorf("/v1/audit-entries shows %d denied entries, want %d", n, len(deniedWrites))
	}
	if strings.Contains(rec.Body.String(), "tok-viewer-vic") {
		t.Error("the token leaked into /v1/audit-entries")
	}

	// The legacy output keeps its shape: no request_id member.
	legacy := send(mux, "GET", "/api/audit", "viewer-vic", "", nil)
	if strings.Contains(legacy.Body.String(), "request_id") {
		t.Error("legacy /api/audit gained a request_id member")
	}
}

func TestOperatorWritesAreNotDenied(t *testing.T) {
	gw, mux := seededGateway(t)
	for _, w := range deniedWrites[:2] {
		send(mux, w.method, w.path, "operator-alice", "", nil)
	}
	if n := len(deniedEntries(gw)); n != 0 {
		t.Errorf("%d denied entries after allowed writes", n)
	}
}

func TestOnlyAuthenticatedDeniesAreAudited(t *testing.T) {
	gw, mux := seededGateway(t)
	before := len(gw.audit.All(context.Background()))
	for i := 0; i < 50; i++ {
		for _, w := range deniedWrites {
			send(mux, w.method, w.path, "", "", nil) // no token
			send(mux, w.method, w.path, "", "", http.Header{"Authorization": {"Bearer forged"}})
		}
	}
	// A planned write needs a token and no scope: a viewer reaches the 501, no denial.
	send(mux, "POST", "/v1/actions", "viewer-vic", `{}`, nil)
	send(mux, "POST", "/v1/actions/act-1/undo", "viewer-vic", "", nil)
	if after := len(gw.audit.All(context.Background())); after != before {
		t.Errorf("unauthenticated or planned calls added %d audit entries", after-before)
	}
}

func TestDeniedAuditRespectsTheIdentityRateLimit(t *testing.T) {
	gw, mux := seededGateway(t)
	l := DefaultLimits()
	l.IPRPS = 0
	l.IdentityRPS, l.IdentityBurst = 0.001, 3
	gw.auth.SetLimits(l)
	for i := 0; i < 20; i++ {
		send(mux, "POST", "/v1/modules/earthworm/pause", "viewer-vic", "", nil)
	}
	if n := len(deniedEntries(gw)); n != 3 {
		t.Errorf("%d denied entries, want 3 (the identity burst)", n)
	}
}

func TestMutation_MissingDeniedAuditIsDetected(t *testing.T) {
	gw, _ := seededGateway(t)
	mux := http.NewServeMux()
	for _, gr := range v1Groups() {
		mux.Handle(gr.Path, gr.chainWith(gw, func(rt v1Route) http.Handler {
			if rt.Public || rt.Planned || rt.Method != http.MethodPost {
				return rt.secured(gw)
			}
			return gw.auth.requireScope(rt.Scope, rt.inner(gw)) // the guard without the audit hook
		}))
	}
	c := &collector{}
	checkDeniedWritesAreAudited(c, gw, mux)
	if len(c.msgs) == 0 {
		t.Fatal("the check passed on a gateway that does not audit denied writes")
	}
}

// ---- RateLimit headers (docs/api-standard.md section 10) ----

func rlGateway(t *testing.T, burst float64) (*Gateway, http.Handler) {
	t.Helper()
	gw, mux := seededGateway(t)
	l := DefaultLimits()
	l.IPRPS = 0
	l.IdentityRPS, l.IdentityBurst = 0.001, burst
	gw.auth.SetLimits(l)
	return gw, mux
}

func rateHeaders(t *testing.T, h http.Header) (limit, remaining, reset int) {
	t.Helper()
	get := func(name string) int {
		v, err := strconv.Atoi(h.Get(name))
		if err != nil {
			t.Fatalf("%s = %q", name, h.Get(name))
		}
		return v
	}
	return get("RateLimit-Limit"), get("RateLimit-Remaining"), get("RateLimit-Reset")
}

func TestRateLimitHeadersCountDown(t *testing.T) {
	_, mux := rlGateway(t, 4)
	for i, want := range []int{3, 2, 1, 0} {
		rec := send(mux, "GET", "/v1/incidents", "viewer-vic", "", nil)
		limit, remaining, reset := rateHeaders(t, rec.Header())
		if limit != 4 || remaining != want || reset < 1 {
			t.Errorf("request %d: limit %d remaining %d reset %d, want 4 %d >=1", i, limit, remaining, reset, want)
		}
	}
	rec := send(mux, "GET", "/v1/incidents", "viewer-vic", "", nil)
	sp, _ := loadSpec()
	checkProblem(t, sp, "429", rec, 429, CodeRateLimited)
	if _, remaining, _ := rateHeaders(t, rec.Header()); remaining != 0 {
		t.Errorf("remaining %d on a 429, want 0", remaining)
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Error("429 lost Retry-After")
	}
	// The bucket belongs to the identity: another identity has its own.
	other := send(mux, "GET", "/v1/incidents", "operator-alice", "", nil)
	if _, remaining, _ := rateHeaders(t, other.Header()); remaining != 3 {
		t.Errorf("another identity: remaining %d, want 3", remaining)
	}
}

func TestRateLimitHeadersOnEveryAuthenticatedStatus(t *testing.T) {
	_, mux := rlGateway(t, 100)
	for name, rec := range map[string]*http.Header{
		"200": hdr(send(mux, "GET", "/v1/incidents", "viewer-vic", "", nil)),
		"403": hdr(send(mux, "POST", "/v1/modules/earthworm/pause", "viewer-vic", "", nil)),
		"400": hdr(send(mux, "GET", "/v1/incidents?nope=1", "viewer-vic", "", nil)),
		"404": hdr(send(mux, "POST", "/v1/modules/nosuch/pause", "operator-alice", "", nil)),
		"501": hdr(send(mux, "GET", "/v1/events", "viewer-vic", "", nil)),
	} {
		if rec.Get("RateLimit-Limit") == "" || rec.Get("RateLimit-Remaining") == "" || rec.Get("RateLimit-Reset") == "" {
			t.Errorf("%s response lacks RateLimit headers: %v", name, *rec)
		}
	}
	// No identity, no bucket, no headers: 401, probes, 404 for unknown paths, legacy routes.
	for name, rec := range map[string]*http.Header{
		"401":    hdr(send(mux, "GET", "/v1/incidents", "", "", nil)),
		"livez":  hdr(send(mux, "GET", "/livez", "", "", nil)),
		"legacy": hdr(send(mux, "GET", "/api/health", "viewer-vic", "", nil)),
	} {
		if rec.Get("RateLimit-Limit") != "" {
			t.Errorf("%s response carries RateLimit headers", name)
		}
	}
}

func hdr(rec interface{ Result() *http.Response }) *http.Header {
	h := rec.Result().Header
	return &h
}

// TestOpenAPIRateLimitHeaders compares the spec with the gateway: every authenticated
// operation declares the three headers on its success response, and a built operation
// sends them.
func TestOpenAPIRateLimitHeaders(t *testing.T) {
	sp, err := loadSpec()
	if err != nil {
		t.Fatal(err)
	}
	_, mux := rlGateway(t, 1000)
	for _, op := range sp.operations() {
		if op.Public {
			continue
		}
		label := op.Method + " " + op.Path
		found := false
		for _, code := range []int{200, 201} {
			resp, ok := sp.responseNode(op, code)
			if !ok {
				continue
			}
			found = true
			for _, h := range []string{"RateLimit-Limit", "RateLimit-Remaining", "RateLimit-Reset"} {
				if at(resp, "headers", h) == nil {
					t.Errorf("%s %d does not declare %s", label, code, h)
				}
			}
		}
		if !found {
			t.Errorf("%s has no 2xx response", label)
		}
		if op.Status == "built-legacy" {
			var h http.Header
			if op.Path == "/v1/actions/{action_id}/approve" {
				h = http.Header{"If-Match": {currentETag(mux, seedActionID)}}
			}
			rec := send(mux, op.Method, concretePath(op.Path), "operator-alice", "", h)
			if rec.Header().Get("RateLimit-Limit") != "1000" {
				t.Errorf("%s sends RateLimit-Limit %q", label, rec.Header().Get("RateLimit-Limit"))
			}
		}
	}
	for _, name := range []string{"RateLimitLimit", "RateLimitRemaining", "RateLimitReset"} {
		if st := at(sp.doc, "components", "headers", name, "x-status"); st != "built" {
			t.Errorf("header %s x-status %v, want built", name, st)
		}
	}
}

// ---- per-route scope matrix over the spec's x-required-scopes ----

// checkScopeMatrix calls every non-public operation of the spec as a viewer, an operator
// and with no token. The expectation comes from the spec's x-required-scopes and from
// the rule that a viewer holds read scopes only. It does not read the code's role table
// except to learn which scopes an operator holds, which the spec lists in section 9.
func checkScopeMatrix(r reporter, sp *spec, mux http.Handler) {
	operatorOnly := map[string]bool{
		"modules:pause": true, "modules:resume": true, "actions:approve": true, "actions:reject": true,
	}
	for _, op := range sp.operations() {
		if op.Public || op.Status != "built-legacy" {
			continue
		}
		label := op.Method + " " + op.Path
		if len(op.Scopes) == 0 {
			r.Errorf("%s: no x-required-scopes", label)
			continue
		}
		wantViewer := http.StatusOK
		for _, s := range op.Scopes {
			if operatorOnly[s] || !strings.HasSuffix(s, ":read") {
				wantViewer = http.StatusForbidden
			}
		}
		target := concretePath(op.Path)

		if rec := send(mux, op.Method, target, "", "", nil); rec.Code != http.StatusUnauthorized {
			r.Errorf("%s with no token: %d, want 401", label, rec.Code)
		}
		rec := send(mux, op.Method, target, "viewer-vic", "", nil)
		if wantViewer == http.StatusForbidden {
			if rec.Code != http.StatusForbidden {
				r.Errorf("%s as viewer: %d, want 403", label, rec.Code)
			} else if m, ok := mustMap(rec); !ok || m["code"] != CodeInsufficientScope || m["required_scope"] != op.Scopes[0] {
				r.Errorf("%s as viewer: body %s", label, rec.Body.String())
			}
		} else if rec.Code == http.StatusUnauthorized || rec.Code == http.StatusForbidden {
			r.Errorf("%s as viewer: %d, want the route to run", label, rec.Code)
		}
		var h http.Header
		if op.Path == "/v1/actions/{action_id}/approve" {
			h = http.Header{"If-Match": {currentETag(mux, seedActionID)}}
		}
		if rec := send(mux, op.Method, target, "operator-alice", "", h); rec.Code == http.StatusUnauthorized || rec.Code == http.StatusForbidden {
			r.Errorf("%s as operator: %d, want the route to run", label, rec.Code)
		}
	}
}

func TestScopeMatrix(t *testing.T) {
	sp, err := loadSpec()
	if err != nil {
		t.Fatal(err)
	}
	_, mux := seededGateway(t)
	c := &collector{}
	checkScopeMatrix(c, sp, mux)
	for _, m := range c.msgs {
		t.Error(m)
	}
	built := 0
	for _, op := range sp.operations() {
		if op.Status == "built-legacy" && !op.Public {
			built++
		}
	}
	if built < 10 {
		t.Errorf("the matrix covered %d operations, expected the built ones", built)
	}
}

// TestScopeMatrixAgreesWithTheRoleTable ties the expectation above to ScopesFor: the
// roles hold exactly the scopes that the spec's operations use.
func TestScopeMatrixAgreesWithTheRoleTable(t *testing.T) {
	sp, _ := loadSpec()
	for _, op := range sp.operations() {
		if op.Public || op.Status != "built-legacy" {
			continue
		}
		for _, s := range op.Scopes {
			if !RoleOperator.HasScope(s) {
				t.Errorf("%s: operator lacks %s", op.ID, s)
			}
			if got, want := RoleViewer.HasScope(s), strings.HasSuffix(s, ":read"); got != want {
				t.Errorf("%s: viewer holds %s = %v, want %v", op.ID, s, got, want)
			}
		}
	}
}

func TestMutation_ScopeMatrixDetectsAGuardThatIsOff(t *testing.T) {
	sp, _ := loadSpec()
	for name, route := range map[string]func(*Gateway, v1Route) http.Handler{
		"no authentication": func(g *Gateway, rt v1Route) http.Handler { return rt.inner(g) },
		"no scope check": func(g *Gateway, rt v1Route) http.Handler {
			return g.auth.requireScope("", rt.inner(g))
		},
		"read scope everywhere": func(g *Gateway, rt v1Route) http.Handler {
			if rt.Public || rt.Planned {
				return rt.secured(g)
			}
			return g.auth.requireScope(ScopeHealthRead, rt.inner(g))
		},
		"write scope everywhere": func(g *Gateway, rt v1Route) http.Handler {
			if rt.Public || rt.Planned {
				return rt.secured(g)
			}
			return g.auth.requireScope(ScopeModulesPause, rt.inner(g))
		},
		"role floor instead of scope": func(g *Gateway, rt v1Route) http.Handler {
			return g.auth.Require(RoleOperator, rt.inner(g))
		},
	} {
		c := &collector{}
		checkScopeMatrix(c, sp, mutatedGateway(t, route))
		if len(c.msgs) == 0 {
			t.Errorf("mutation %q: the matrix still passed", name)
		}
	}
}

// TestMutation_RoleTableChangeIsDetected widens the viewer role by one write scope and
// expects the matrix to fail.
func TestMutation_RoleTableChangeIsDetected(t *testing.T) {
	sp, _ := loadSpec()
	saved := viewerScopes
	defer func() { viewerScopes = saved }()
	viewerScopes = append(append([]string(nil), saved...), ScopeModulesPause)
	_, mux := seededGateway(t)
	c := &collector{}
	checkScopeMatrix(c, sp, mux)
	if len(c.msgs) == 0 {
		t.Fatal("a viewer holding modules:pause passed the matrix")
	}
}
