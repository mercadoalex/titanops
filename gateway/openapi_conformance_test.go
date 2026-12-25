package gateway

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	events "github.com/mercadoalex/titanops/shared/titanops-events"
)

// The conformance test compares the gateway with api/openapi/titanops-v1.yaml:
//
//   - the route table and the mux patterns are exactly the paths of the spec,
//   - every built-legacy operation is routed with the right method, security and scope,
//     and its real response validates against the response schema,
//   - every planned operation answers its documented problem,
//   - every error the gateway produces is a problem that the spec documents.
//
// The checks take a reporter so that mutation tests can run them against a gateway with
// a guard removed and assert that they notice.

// reporter is the part of testing.TB the checks use.
type reporter interface {
	Errorf(format string, args ...any)
}

// collector records errors instead of failing a test.
type collector struct{ msgs []string }

func (c *collector) Errorf(format string, args ...any) {
	c.msgs = append(c.msgs, fmt.Sprintf(format, args...))
}

const (
	seedActionID   = "act-1"
	seedIncidentID = "0190a1b2-c3d4-7e5f-8a6b-7c8d9e0f1a2b"
)

// legacySeededGateway is seededGateway with the rollback flag on, for the tests of the
// legacy POST /api/overrides handler (decision_guard_test.go).
func legacySeededGateway(t *testing.T) (*Gateway, *http.ServeMux) {
	t.Helper()
	t.Setenv(EnvLegacyOverrides, "enabled")
	return seededGateway(t)
}

// seededGateway returns a gateway with deterministic data in every store.
func seededGateway(t *testing.T) (*Gateway, *http.ServeMux) {
	t.Helper()
	gw := NewGateway()
	gw.SetAuthenticator(testAuthenticator(t))
	gw.SetCursorKey(testCursorKey)
	ctx := context.Background()

	fixed := time.Date(2030, 1, 2, 3, 0, 0, 0, time.UTC)
	gw.SetModuleHealthSource(&fakeHealthSource{records: []ModuleHealthRecord{
		{Module: "earthworm", State: HealthStateHealthy, LastCheck: fixed},
		{Module: "tlapix", State: HealthStateHealthy, LastCheck: fixed},
		{Module: "ebeecontrol", State: HealthStateHealthy, LastCheck: fixed},
		{Module: "quack", State: HealthStateHealthy, LastCheck: fixed},
	}})
	gw.actions.Add(ctx, AutonomousAction{
		ID: seedActionID, Module: "earthworm", ActionType: "cordon_node", Confidence: 0.87,
		Reasoning: ReasoningChain{Observation: "node not ready", Analysis: "kubelet down", Action: "cordon", Alternatives: []string{"wait"}},
		Outcome:   "pending", Timestamp: time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC),
	})
	gw.actions.Add(ctx, AutonomousAction{
		ID: "act-2", Module: "tlapix", ActionType: "block_egress", Confidence: 0.5,
		Reasoning: ReasoningChain{Observation: "o", Analysis: "a", Action: "x"},
		Outcome:   "failed", Timestamp: time.Date(2030, 1, 2, 4, 4, 5, 0, time.UTC),
	})
	gw.audit.RecordAction(ctx, AutonomousAction{
		ID: seedActionID, Module: "earthworm", ActionType: "cordon_node", Confidence: 0.87,
		Reasoning: ReasoningChain{Observation: "node not ready", Analysis: "kubelet down", Action: "cordon"},
		Outcome:   "pending", Timestamp: time.Date(2030, 1, 2, 3, 4, 6, 0, time.UTC),
	})
	in, extra := goldenIncident()
	gw.correlations.SetOptions(events.Options{Now: fixedNow})
	if err := gw.correlations.AddIncident(ctx, in, extra); err != nil {
		t.Fatal(err)
	}
	gw.ollinai.AddDeployment(ctx, DeploymentRiskEntry{
		Service: "checkout", CommitSHA: "abc1234", Deployer: "ci", RiskScore: 70,
		RiskFactors: []string{"large diff"}, Timestamp: "2030-01-02T03:00:00Z",
	})
	gw.ollinai.UpdateDORAMetrics(ctx, &DORAMetrics{DeploymentFrequency: 2, LeadTimeForChanges: 3, ChangeFailureRate: 0.1, MeanTimeToRecovery: 4, UpdatedAt: "2030-01-02T03:00:00Z"})
	gw.SetInfoProvider(func(context.Context) PlatformInfo {
		return PlatformInfo{Platform: "titanops", Version: "0.1.0", Cluster: "test", Components: map[string]bool{"gateway": true, "kernel": true}}
	})
	mux := http.NewServeMux()
	gw.RegisterRoutes(mux)
	return gw, mux
}

// concretePath fills the path parameters of a spec path with values that exist in the seeded gateway.
func concretePath(path string) string {
	r := strings.NewReplacer(
		"{action_id}", seedActionID,
		"{module_id}", "earthworm",
		"{incident_id}", seedIncidentID,
		"{event_id}", "0190a1b2-c3d4-4e5f-8a6b-7c8d9e0f1a2c",
	)
	return r.Replace(path)
}

var keyCounter atomic.Int64

// testCursorKey is the cursor signing key of the test gateways.
var testCursorKey = []byte("0123456789abcdef0123456789abcdef")

// send calls a route. A state-changing /v1 request without an Idempotency-Key gets a
// fresh one, because every such route requires it. Tests of the key itself use sendRaw.
func send(mux http.Handler, method, target, as string, body string, hdr http.Header) *httptest.ResponseRecorder {
	if method == http.MethodPost && strings.HasPrefix(target, "/v1/") && len(hdr["Idempotency-Key"]) == 0 {
		h := http.Header{}
		for k, v := range hdr {
			h[k] = v
		}
		h.Set("Idempotency-Key", fmt.Sprintf("test-key-%016d", keyCounter.Add(1)))
		hdr = h
	}
	return sendRaw(mux, method, target, as, body, hdr)
}

func sendRaw(mux http.Handler, method, target, as string, body string, hdr http.Header) *httptest.ResponseRecorder {
	var rd *strings.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	var req *http.Request
	if rd != nil {
		req = httptest.NewRequest(method, target, rd)
	} else {
		req = httptest.NewRequest(method, target, nil)
	}
	for k, v := range hdr {
		req.Header[k] = v
	}
	if as != "" {
		authAs(req, as)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func jsonBody(rec *httptest.ResponseRecorder) (any, error) { return decodeJSON(rec.Body.Bytes()) }

// checkProblem verifies that rec is a well-formed problem for wantStatus and wantCode.
func checkProblem(r reporter, sp *spec, label string, rec *httptest.ResponseRecorder, wantStatus int, wantCode string) {
	if rec.Code != wantStatus {
		r.Errorf("%s: status %d, want %d (body %q)", label, rec.Code, wantStatus, rec.Body.String())
		return
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/problem+json" {
		r.Errorf("%s: Content-Type %q, want application/problem+json", label, ct)
		return
	}
	v, err := jsonBody(rec)
	if err != nil {
		r.Errorf("%s: body is not JSON: %v", label, err)
		return
	}
	for _, e := range sp.check(map[string]any{"$ref": "#/components/schemas/Problem"}, v, "problem") {
		r.Errorf("%s: %s", label, e)
	}
	m, _ := v.(map[string]any)
	if m["code"] != wantCode {
		r.Errorf("%s: code %v, want %s", label, m["code"], wantCode)
	}
	if m["type"] != problemTypePrefix+strings.ReplaceAll(wantCode, "_", "-") {
		r.Errorf("%s: type %v does not match the code", label, m["type"])
	}
	if int(m["status"].(float64)) != wantStatus {
		r.Errorf("%s: status member %v differs from the HTTP status", label, m["status"])
	}
	if id := rec.Header().Get("X-Request-Id"); id == "" || m["request_id"] != id {
		r.Errorf("%s: request_id %v does not match X-Request-Id %q", label, m["request_id"], id)
	}
}

// checkRouteTable compares the route table and the registered mux patterns with the spec.
func checkRouteTable(r reporter, sp *spec, g *Gateway) {
	specOps := map[string]operation{}
	for _, op := range sp.operations() {
		specOps[op.Method+" "+op.Path] = op
	}
	codeOps := map[string]v1Route{}
	for _, rt := range v1Routes() {
		codeOps[rt.Method+" "+rt.Path] = rt
	}
	for k, rt := range codeOps {
		op, ok := specOps[k]
		if !ok {
			r.Errorf("route %s is in the gateway but not in the spec", k)
			continue
		}
		if op.ID != rt.OperationID {
			r.Errorf("%s: operationId %q in the spec, %q in the gateway", k, op.ID, rt.OperationID)
		}
		if (op.Status == "planned") != rt.Planned {
			r.Errorf("%s: x-status %q in the spec but Planned=%v in the gateway", k, op.Status, rt.Planned)
		}
		if op.Status != "planned" && op.Status != "built-legacy" && op.Status != "built" {
			r.Errorf("%s: x-status %q is not built, built-legacy or planned", k, op.Status)
		}
		if op.Status == "built" && !op.Public {
			r.Errorf("%s: x-status built is only for the public probes", k)
		}
		if op.Public != rt.Public {
			r.Errorf("%s: public=%v in the spec, %v in the gateway", k, op.Public, rt.Public)
		}
		if !rt.Public && (len(op.Scopes) != 1 || op.Scopes[0] != rt.Scope) {
			r.Errorf("%s: scopes %v in the spec, %q in the gateway", k, op.Scopes, rt.Scope)
		}
	}
	for k := range specOps {
		if _, ok := codeOps[k]; !ok {
			r.Errorf("operation %s is in the spec but not routed by the gateway", k)
		}
	}

	// Every pattern on the mux is a spec path, the /v1/ catch-all or a legacy alias.
	want := map[string]bool{"/v1/": true}
	for _, op := range sp.operations() {
		want[op.Path] = true
	}
	for _, lr := range legacyRoutes {
		want[lr.Path] = true
	}
	got := map[string]bool{}
	for _, p := range g.Patterns() {
		got[p] = true
		if !want[p] {
			r.Errorf("mux pattern %s is not in the spec", p)
		}
	}
	for p := range want {
		if !got[p] {
			r.Errorf("spec path or legacy alias %s is not registered on the mux", p)
		}
	}
}

// checkScopesDocumented verifies the scope names in the spec against the role mapping.
func checkScopesDocumented(r reporter, sp *spec) {
	known := map[string]bool{}
	for _, role := range []Role{RoleViewer, RoleOperator} {
		for _, s := range ScopesFor(role) {
			known[s] = true
		}
	}
	for _, s := range []string{ScopeActionsPropose, ScopeActionsUndo} {
		known[s] = true // planned: no static token holds them
	}
	for _, op := range sp.operations() {
		if op.Public {
			continue
		}
		if len(op.Scopes) == 0 {
			r.Errorf("%s %s has no x-required-scopes", op.Method, op.Path)
		}
		for _, s := range op.Scopes {
			if !known[s] {
				r.Errorf("%s %s: scope %q is unknown to the gateway", op.Method, op.Path, s)
			}
		}
	}
}

// checkAuth verifies, for every non-public operation, that a missing token is 401, that
// a viewer is stopped on routes that need a write scope, and that a token with the scope
// gets past authorization.
func checkAuth(r reporter, sp *spec, mux http.Handler) {
	for _, op := range sp.operations() {
		if op.Public {
			continue
		}
		label := op.Method + " " + op.Path
		target := concretePath(op.Path)

		rec := send(mux, op.Method, target, "", "", nil)
		checkProblem(r, sp, label+" without token", rec, http.StatusUnauthorized, CodeUnauthenticated)
		if rec.Header().Get("WWW-Authenticate") == "" {
			r.Errorf("%s without token: no WWW-Authenticate header", label)
		}
		rec = send(mux, op.Method, target, "", "", http.Header{"Authorization": {"Bearer not-a-real-token"}})
		checkProblem(r, sp, label+" with a bad token", rec, http.StatusUnauthorized, CodeUnauthenticated)

		if op.Status == "planned" {
			continue // planned routes need a token and no scope
		}
		scope := op.Scopes[0]
		if !RoleViewer.HasScope(scope) {
			rec = send(mux, op.Method, target, "viewer-vic", "", nil)
			checkProblem(r, sp, label+" as viewer", rec, http.StatusForbidden, CodeInsufficientScope)
			if m, ok := mustMap(rec); ok && m["required_scope"] != scope {
				r.Errorf("%s as viewer: required_scope %v, want %s", label, m["required_scope"], scope)
			}
		}
		rec = send(mux, op.Method, target, "operator-alice", "", nil)
		if rec.Code == http.StatusUnauthorized || rec.Code == http.StatusForbidden {
			r.Errorf("%s as operator: status %d, want the route to run", label, rec.Code)
		}
	}
}

func mustMap(rec *httptest.ResponseRecorder) (map[string]any, bool) {
	v, err := jsonBody(rec)
	if err != nil {
		return nil, false
	}
	m, ok := v.(map[string]any)
	return m, ok
}

// currentETag reads the ETag of an action from its explanation.
func currentETag(mux http.Handler, id string) string {
	return send(mux, "GET", "/v1/actions/"+id+"/explanation", "viewer-vic", "", nil).Header().Get("ETag")
}

// checkBuiltOperations calls every built-legacy operation and validates the real response.
func checkBuiltOperations(r reporter, sp *spec, gw *Gateway, mux http.Handler) {
	for _, op := range sp.operations() {
		if op.Status != "built-legacy" {
			continue
		}
		label := op.Method + " " + op.Path
		var hdr http.Header
		// Approve and reject both need a pending action: put the seed action back.
		gw.actions.setOutcomeForTest(seedActionID, OutcomePending)
		if op.Method == "POST" && op.Path == "/v1/actions/{action_id}/approve" {
			hdr = http.Header{"If-Match": {currentETag(mux, seedActionID)}}
		}
		rec := send(mux, op.Method, concretePath(op.Path), "operator-alice", "", hdr)
		if !sp.declares(op, rec.Code) {
			r.Errorf("%s: status %d is not documented", label, rec.Code)
		}
		if rec.Code != http.StatusOK {
			r.Errorf("%s: status %d, want 200 (body %q)", label, rec.Code, rec.Body.String())
			continue
		}
		if ct := rec.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
			r.Errorf("%s: Content-Type %q", label, ct)
		}
		schema, ok := sp.schemaFor(op, 200, "application/json")
		if !ok {
			r.Errorf("%s: spec has no application/json schema for 200", label)
			continue
		}
		v, err := jsonBody(rec)
		if err != nil {
			r.Errorf("%s: body is not JSON: %v", label, err)
			continue
		}
		for _, e := range sp.check(schema, v, "body") {
			r.Errorf("%s: %s (body %s)", label, e, strings.TrimSpace(rec.Body.String()))
		}
		checkReplayHeaders(r, sp, op, label, mux, rec, hdr)
		// Every collection uses the {items} envelope, never a bare array.
		if _, bare := v.([]any); bare {
			r.Errorf("%s: bare array, want the {items} envelope", label)
		}
	}
}

// specHeader reports whether the 200 response of the operation documents a header.
func specHeader(sp *spec, op operation, name string) bool {
	node, ok := sp.responseNode(op, 200)
	if !ok {
		return false
	}
	hs, _ := node["headers"].(map[string]any)
	_, ok = hs[name]
	return ok
}

// checkReplayHeaders verifies the replay headers of idempotent operations (a replay sends
// X-Original-Request-Id with the id of the first response and its own X-Request-Id) and
// the audit eviction header.
func checkReplayHeaders(r reporter, sp *spec, op operation, label string, mux http.Handler, first *httptest.ResponseRecorder, hdr http.Header) {
	if op.Method == "GET" && op.Path == "/v1/audit-entries" {
		if !specHeader(sp, op, auditEvictedHeader) {
			r.Errorf("%s: the spec does not document %s", label, auditEvictedHeader)
		}
		if first.Header().Get(auditEvictedHeader) == "" {
			r.Errorf("%s: no %s header", label, auditEvictedHeader)
		}
	}
	if op.Method != "POST" {
		return
	}
	if !specHeader(sp, op, replayedHeader) {
		return
	}
	if !specHeader(sp, op, originalRequestIDHeader) {
		r.Errorf("%s: the spec documents %s but not %s", label, replayedHeader, originalRequestIDHeader)
	}
	// The first call already used a fresh key. Send a request with a known key twice.
	h := http.Header{}
	for k, v := range hdr {
		h[k] = v
	}
	h.Set("Idempotency-Key", "conformance-replay-"+strings.ReplaceAll(label, " ", "")[:8]+fmt.Sprint(keyCounter.Add(1)))
	a := sendRaw(mux, op.Method, concretePath(op.Path), "operator-alice", "", h)
	b := sendRaw(mux, op.Method, concretePath(op.Path), "operator-alice", "", h)
	if b.Header().Get(replayedHeader) != "true" {
		return // a decision on a decided action conflicts instead of replaying, which is fine
	}
	if b.Header().Get(originalRequestIDHeader) != a.Header().Get(requestIDHeader) || b.Header().Get(requestIDHeader) == a.Header().Get(requestIDHeader) {
		r.Errorf("%s: replay ids: original %q replay %q first %q", label, b.Header().Get(originalRequestIDHeader), b.Header().Get(requestIDHeader), a.Header().Get(requestIDHeader))
	}
}

// checkPlannedOperations verifies that planned routes answer 501 with no data.
func checkPlannedOperations(r reporter, sp *spec, mux http.Handler) {
	for _, op := range sp.operations() {
		if op.Status != "planned" {
			continue
		}
		label := op.Method + " " + op.Path
		as := "viewer-vic"
		if op.Public {
			as = ""
		}
		rec := send(mux, op.Method, concretePath(op.Path), as, "", nil)
		checkProblem(r, sp, label, rec, http.StatusNotImplemented, CodeNotImplemented)
		if !sp.declares(op, 501) {
			r.Errorf("%s: spec does not document 501", label)
		}
	}
}

// checkErrors exercises the error model and checks that each error is documented.
func checkErrors(r reporter, sp *spec, gw *Gateway, mux http.Handler) {
	ops := map[string]operation{}
	for _, op := range sp.operations() {
		ops[op.Method+" "+op.Path] = op
	}
	big := `{"reason":"` + strings.Repeat("a", maxBodyBytes) + `"}`
	jsonHdr := http.Header{"Content-Type": {"application/json"}}
	cases := []struct {
		name, method, target, as, body string
		hdr                            http.Header
		status                         int
		code                           string
		route                          string // spec operation that must document the status, "" for global
	}{
		{"invalid id", "GET", "/v1/actions/bad%20id/explanation", "viewer-vic", "", nil, 400, CodeInvalidID, "GET /v1/actions/{action_id}/explanation"},
		{"unknown action", "GET", "/v1/actions/nope/explanation", "viewer-vic", "", nil, 404, CodeNotFound, "GET /v1/actions/{action_id}/explanation"},
		{"unknown route", "GET", "/v1/nothing", "", "", nil, 404, CodeNotFound, ""},
		{"trailing slash", "GET", "/v1/incidents/", "viewer-vic", "", nil, 404, CodeNotFound, ""},
		{"wrong method", "DELETE", "/v1/incidents", "viewer-vic", "", nil, 405, CodeMethodNotAllowed, "GET /v1/incidents"},
		{"cors preflight", "OPTIONS", "/v1/incidents", "", "", http.Header{"Origin": {"https://evil.example"}, "Access-Control-Request-Method": {"GET"}}, 405, CodeMethodNotAllowed, ""},
		{"unknown module", "POST", "/v1/modules/nope/pause", "operator-alice", "", nil, 404, CodeNotFound, "POST /v1/modules/{module_id}/pause"},
		{"invalid module id", "POST", "/v1/modules/BAD_ID/pause", "operator-alice", "", nil, 400, CodeInvalidID, "POST /v1/modules/{module_id}/pause"},
		{"unknown approve", "POST", "/v1/actions/nope/approve", "operator-alice", "", nil, 404, CodeNotFound, "POST /v1/actions/{action_id}/approve"},
		{"body too large", "POST", "/v1/modules/earthworm/pause", "operator-alice", big, jsonHdr, 413, CodeBodyTooLarge, "POST /v1/modules/{module_id}/pause"},
		{"wrong media type", "POST", "/v1/modules/earthworm/pause", "operator-alice", `{}`, http.Header{"Content-Type": {"text/plain"}}, 415, CodeUnsupportedMedia, "POST /v1/modules/{module_id}/pause"},
		{"unknown field", "POST", "/v1/modules/earthworm/pause", "operator-alice", `{"operator_id":"x"}`, jsonHdr, 400, CodeUnknownField, "POST /v1/modules/{module_id}/pause"},
		{"trailing data", "POST", "/v1/modules/earthworm/pause", "operator-alice", `{} {}`, jsonHdr, 400, CodeMalformedBody, "POST /v1/modules/{module_id}/pause"},
		{"malformed json", "POST", "/v1/modules/earthworm/pause", "operator-alice", `{`, jsonHdr, 400, CodeMalformedBody, "POST /v1/modules/{module_id}/pause"},
		{"invalid utf-8", "POST", "/v1/modules/earthworm/pause", "operator-alice", "{\"reason\":\"\xff\"}", jsonHdr, 400, CodeMalformedBody, "POST /v1/modules/{module_id}/pause"},
		{"unknown query parameter", "GET", "/v1/incidents?bogus=1", "viewer-vic", "", nil, 400, CodeValidationFailed, "GET /v1/incidents"},
		{"page_size too big", "GET", "/v1/actions?page_size=201", "viewer-vic", "", nil, 400, CodeValidationFailed, "GET /v1/actions"},
		{"page_size zero", "GET", "/v1/actions?page_size=0", "viewer-vic", "", nil, 400, CodeValidationFailed, "GET /v1/actions"},
		{"bad cursor", "GET", "/v1/actions?cursor=abc", "viewer-vic", "", nil, 400, CodeInvalidCursor, "GET /v1/actions"},
		{"empty idempotency key", "POST", "/v1/modules/earthworm/pause", "operator-alice", "", http.Header{"Idempotency-Key": {""}}, 400, CodeValidationFailed, "POST /v1/modules/{module_id}/pause"},
		{"short idempotency key", "POST", "/v1/modules/earthworm/pause", "operator-alice", "", http.Header{"Idempotency-Key": {"short"}}, 400, CodeValidationFailed, "POST /v1/modules/{module_id}/pause"},
		{"approve without if-match", "POST", "/v1/actions/act-2/approve", "operator-alice", "", nil, 428, CodePreconditionRequired, "POST /v1/actions/{action_id}/approve"},
		{"approve with stale if-match", "POST", "/v1/actions/act-2/approve", "operator-alice", "", http.Header{"If-Match": {`"stale"`}}, 412, CodePreconditionFailed, "POST /v1/actions/{action_id}/approve"},
		{"bad timestamp", "GET", "/v1/audit-entries?time_after=yesterday", "viewer-vic", "", nil, 400, CodeValidationFailed, "GET /v1/audit-entries"},
		{"uri too long", "GET", "/v1/incidents?module=" + strings.Repeat("a", maxURILength), "viewer-vic", "", nil, 414, CodeURITooLong, ""},
		{"info not ready is documented", "GET", "/v1/info?x=1", "viewer-vic", "", nil, 400, CodeValidationFailed, "GET /v1/info"},
	}
	for _, c := range cases {
		rec := send(mux, c.method, c.target, c.as, c.body, c.hdr)
		checkProblem(r, sp, c.name, rec, c.status, c.code)
		if c.route != "" {
			if op, ok := ops[c.route]; !ok || !sp.declares(op, c.status) {
				r.Errorf("%s: the spec does not document %d for %s", c.name, c.status, c.route)
			}
		}
		for h := range rec.Header() {
			if strings.HasPrefix(strings.ToLower(h), "access-control-") {
				r.Errorf("%s: unexpected CORS header %s", c.name, h)
			}
		}
	}
	// A decision on an action that is not pending is a documented 409.
	gw.actions.setOutcomeForTest(seedActionID, OutcomePending)
	if rec := send(mux, "POST", "/v1/actions/act-1/reject", "operator-alice", "", nil); rec.Code != 200 {
		r.Errorf("reject of a pending action: %d", rec.Code)
	}
	for _, op := range []string{"approve", "reject"} {
		h := http.Header{}
		if op == "approve" {
			h.Set("If-Match", currentETag(mux, seedActionID))
		}
		rec := send(mux, "POST", "/v1/actions/act-1/"+op, "operator-alice", "", h)
		route := "POST /v1/actions/{action_id}/" + op
		checkProblem(r, sp, op+" of a decided action", rec, 409, CodeStateConflict)
		if o, ok := ops[route]; !ok || !sp.declares(o, 409) {
			r.Errorf("the spec does not document 409 for %s", route)
		}
	}
	rec := send(mux, "DELETE", "/v1/incidents", "viewer-vic", "", nil)
	if rec.Header().Get("Allow") != "GET" {
		r.Errorf("405 without Allow: %q", rec.Header().Get("Allow"))
	}
}

// paramOf returns the resolved parameter (in, name) of an operation.
func paramOf(sp *spec, op operation, in, name string) (map[string]any, bool) {
	list, _ := op.Node["parameters"].([]any)
	for _, p := range list {
		r, err := sp.resolve(p)
		if err != nil {
			continue
		}
		m, _ := r.(map[string]any)
		if m["in"] == in && m["name"] == name {
			return m, true
		}
	}
	return nil, false
}

// checkParameters compares the pagination, idempotency and conditional parameters of the
// spec with what the gateway enforces.
func checkParameters(r reporter, sp *spec) {
	for _, op := range sp.operations() {
		label := op.Method + " " + op.Path
		if op.Status == "built-legacy" && op.Method == "POST" {
			p, ok := paramOf(sp, op, "header", "Idempotency-Key")
			if !ok || p["required"] != true {
				r.Errorf("%s: Idempotency-Key must be a required header", label)
			}
			if _, planned := p["x-status"]; planned {
				r.Errorf("%s: Idempotency-Key is still marked planned", label)
			}
		}
		switch op.ID {
		case "approveAction":
			if p, ok := paramOf(sp, op, "header", "If-Match"); !ok || p["required"] != true {
				r.Errorf("%s: If-Match must be required", label)
			}
			for _, st := range []int{409, 412, 428} {
				if !sp.declares(op, st) {
					r.Errorf("%s: %d is not documented", label, st)
				}
			}
		case "rejectAction":
			if p, ok := paramOf(sp, op, "header", "If-Match"); !ok || p["required"] == true {
				r.Errorf("%s: If-Match must be present and optional", label)
			}
			if !sp.declares(op, 409) {
				r.Errorf("%s: 409 is not documented", label)
			}
		case "getActionExplanation":
			if _, ok := paramOf(sp, op, "header", "If-None-Match"); !ok {
				r.Errorf("%s: If-None-Match is not documented", label)
			}
			if !sp.declares(op, 304) {
				r.Errorf("%s: 304 is not documented", label)
			}
			if _, ok := at(op.Node, "responses", "200", "headers", "ETag").(map[string]any); !ok {
				r.Errorf("%s: the 200 response does not document ETag", label)
			}
		case "listIncidents", "listActions", "listAuditEntries":
			ps, ok := paramOf(sp, op, "query", "page_size")
			if !ok {
				r.Errorf("%s: page_size is not documented", label)
			} else if _, planned := ps["x-status"]; planned {
				r.Errorf("%s: page_size is still marked planned", label)
			} else {
				sch, _ := ps["schema"].(map[string]any)
				if sch["minimum"] != 1 || sch["maximum"] != MaxPageSize || sch["default"] != DefaultPageSize {
					r.Errorf("%s: page_size schema %v differs from the gateway limits", label, sch)
				}
			}
			if c, ok := paramOf(sp, op, "query", "cursor"); !ok {
				r.Errorf("%s: cursor is not documented", label)
			} else if _, planned := c["x-status"]; planned {
				r.Errorf("%s: cursor is still marked planned", label)
			}
			if !sp.declares(op, 503) {
				r.Errorf("%s: 503 is not documented", label)
			}
		}
	}
}

func TestOpenAPIConformance(t *testing.T) {
	sp, err := loadSpec()
	if err != nil {
		t.Fatal(err)
	}
	gw, mux := seededGateway(t)
	t.Run("route table matches spec", func(t *testing.T) { checkRouteTable(t, sp, gw) })
	t.Run("parameters", func(t *testing.T) { checkParameters(t, sp) })
	t.Run("scopes documented", func(t *testing.T) { checkScopesDocumented(t, sp) })
	t.Run("authentication and scopes", func(t *testing.T) { checkAuth(t, sp, mux) })
	t.Run("built-legacy operations", func(t *testing.T) { checkBuiltOperations(t, sp, gw, mux) })
	t.Run("planned operations", func(t *testing.T) { checkPlannedOperations(t, sp, mux) })
	t.Run("error model", func(t *testing.T) { checkErrors(t, sp, gw, mux) })
	t.Run("legacy aliases", func(t *testing.T) { checkLegacyAliases(t, sp) })
}

// checkLegacyAliases verifies that every legacy route points at a built-legacy /v1 operation.
func checkLegacyAliases(r reporter, sp *spec) {
	built := map[string]bool{}
	for _, op := range sp.operations() {
		if op.Status == "built-legacy" {
			built[op.Path] = true
		}
	}
	for _, lr := range legacyRoutes {
		for _, part := range strings.Split(lr.Successor, ", ") {
			if !strings.HasSuffix(part, `; rel="successor-version"`) || !strings.HasPrefix(part, "<") {
				r.Errorf("%s: malformed Link %q", lr.Path, part)
				continue
			}
			ref := strings.TrimSuffix(strings.TrimPrefix(part, "<"), `>; rel="successor-version"`)
			path, err := url.PathUnescape(ref)
			if err != nil || !built[path] {
				r.Errorf("%s: Link target %q is not a built-legacy /v1 path", lr.Path, ref)
			}
		}
	}
	// Every built-legacy op that has a legacy equivalent is the target of some alias,
	// except the two that live outside the gateway package (/api/info, /api/modules/health).
	targets := map[string]bool{}
	for _, lr := range legacyRoutes {
		for _, part := range strings.Split(lr.Successor, ", ") {
			p, _ := url.PathUnescape(strings.TrimSuffix(strings.TrimPrefix(part, "<"), `>; rel="successor-version"`))
			targets[p] = true
		}
	}
	var missing []string
	for p := range built {
		if !targets[p] && p != "/v1/info" {
			missing = append(missing, p)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		r.Errorf("built-legacy paths with no legacy alias: %v", missing)
	}
}

// ---- mutation checks: a removed guard must make the conformance checks fail ----

// mutatedGateway builds a mux whose /v1 routes use route instead of the real chain.
func mutatedGateway(t *testing.T, route func(g *Gateway, rt v1Route) http.Handler) http.Handler {
	t.Helper()
	gw, _ := seededGateway(t)
	mux := http.NewServeMux()
	for _, gr := range v1Groups() {
		mux.Handle(gr.Path, gr.chainWith(gw, func(rt v1Route) http.Handler { return route(gw, rt) }))
	}
	return mux
}

func TestMutation_RemovingAuthenticationIsDetected(t *testing.T) {
	sp, _ := loadSpec()
	mux := mutatedGateway(t, func(g *Gateway, rt v1Route) http.Handler { return rt.inner(g) })
	c := &collector{}
	checkAuth(c, sp, mux)
	if len(c.msgs) == 0 {
		t.Fatal("checkAuth passed on a gateway with no authentication")
	}
}

func TestMutation_RemovingTheScopeCheckIsDetected(t *testing.T) {
	sp, _ := loadSpec()
	// Authentication stays. Only the scope check is dropped: any valid token may call any route.
	mux := mutatedGateway(t, func(g *Gateway, rt v1Route) http.Handler {
		return g.auth.requireScope("", rt.inner(g))
	})
	c := &collector{}
	checkAuth(c, sp, mux)
	found := false
	for _, m := range c.msgs {
		if strings.Contains(m, "as viewer") {
			found = true
		}
	}
	if !found {
		t.Fatalf("checkAuth did not notice a viewer reaching a write route: %v", c.msgs)
	}
}

func TestMutation_WrongScopeIsDetected(t *testing.T) {
	sp, _ := loadSpec()
	// Every route demands the read scope: write routes are then open to viewers.
	mux := mutatedGateway(t, func(g *Gateway, rt v1Route) http.Handler {
		if rt.Public || rt.Planned {
			return rt.secured(g)
		}
		return g.auth.requireScope(ScopeHealthRead, rt.inner(g))
	})
	c := &collector{}
	checkAuth(c, sp, mux)
	if len(c.msgs) == 0 {
		t.Fatal("checkAuth passed on a gateway that demands the wrong scope")
	}
}

func TestMutation_LegacyErrorFormatIsDetected(t *testing.T) {
	sp, _ := loadSpec()
	// /v1 routes behind the legacy plain text guard.
	mux := mutatedGateway(t, func(g *Gateway, rt v1Route) http.Handler {
		if rt.Public {
			return rt.inner(g)
		}
		return g.auth.Require(RoleViewer, rt.inner(g))
	})
	c := &collector{}
	checkAuth(c, sp, mux)
	if len(c.msgs) == 0 {
		t.Fatal("checkAuth passed on routes that answer with plain text errors")
	}
}

func TestMutation_BareArrayEnvelopeIsDetected(t *testing.T) {
	sp, _ := loadSpec()
	// Legacy handlers behind a /v1 path: bare arrays and legacy field names.
	gw, _ := seededGateway(t)
	mux := http.NewServeMux()
	mux.Handle("/v1/incidents", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gw.handleCorrelations(w, r)
	}))
	var op operation
	for _, o := range sp.operations() {
		if o.ID == "listIncidents" {
			op = o
		}
	}
	rec := send(mux, "GET", "/v1/incidents", "", "", nil)
	schema, _ := sp.schemaFor(op, 200, "application/json")
	v, err := jsonBody(rec)
	if err != nil {
		t.Fatal(err)
	}
	if len(sp.check(schema, v, "body")) == 0 {
		t.Fatal("a bare array validated against the IncidentPage schema")
	}
}

func TestMutation_MissingRouteIsDetected(t *testing.T) {
	sp, _ := loadSpec()
	gw, _ := seededGateway(t)
	gw.patterns = gw.patterns[:len(gw.patterns)-1] // forget the last alias
	c := &collector{}
	checkRouteTable(c, sp, gw)
	if len(c.msgs) == 0 {
		t.Fatal("checkRouteTable passed with a route missing")
	}
}

func TestMutation_ExtraMuxRouteIsDetected(t *testing.T) {
	sp, _ := loadSpec()
	gw, _ := seededGateway(t)
	gw.patterns = append(gw.patterns, "/v1/secret")
	c := &collector{}
	checkRouteTable(c, sp, gw)
	if len(c.msgs) == 0 {
		t.Fatal("checkRouteTable passed with a route that is not in the spec")
	}
}

func TestMutation_SchemaCheckerRejectsBadValues(t *testing.T) {
	sp, _ := loadSpec()
	bad := []any{
		map[string]any{"items": "x"},
		map[string]any{},
		map[string]any{"items": []any{map[string]any{"id": 1}}},
	}
	for i, v := range bad {
		if len(sp.check(map[string]any{"$ref": "#/components/schemas/IncidentPage"}, v, "v")) == 0 {
			t.Errorf("case %d: invalid value accepted", i)
		}
	}
	incident := map[string]any{
		"id": seedIncidentID, "modules": []any{"earthworm"}, "confidence": 101.0, "narrative": "n",
		"matched_attributes": []any{}, "detected_at": "2030-01-02T03:04:05Z", "action_taken": false,
	}
	if len(sp.check(map[string]any{"$ref": "#/components/schemas/Incident"}, incident, "v")) == 0 {
		t.Error("confidence 101 accepted")
	}
	incident["confidence"] = 100.0
	incident["extra"] = true
	incident["detected_at"] = "not a time"
	if errs := sp.check(map[string]any{"$ref": "#/components/schemas/Incident"}, incident, "v"); len(errs) == 0 {
		t.Error("bad date-time accepted")
	}
}

func TestMutation_OptionalIdempotencyKeyInTheSpecIsDetected(t *testing.T) {
	sp, err := loadSpec()
	if err != nil {
		t.Fatal(err)
	}
	for _, op := range sp.operations() {
		if op.ID == "pauseModule" {
			p, _ := paramOf(sp, op, "header", "Idempotency-Key")
			p["required"] = false
		}
		if op.ID == "listActions" {
			p, _ := paramOf(sp, op, "query", "page_size")
			p["x-status"] = "planned"
		}
	}
	var c collector
	checkParameters(&c, sp)
	joined := strings.Join(c.msgs, "\n")
	if !strings.Contains(joined, "Idempotency-Key must be a required header") || !strings.Contains(joined, "page_size is still marked planned") {
		t.Errorf("spec mutations went unnoticed: %v", c.msgs)
	}
}
