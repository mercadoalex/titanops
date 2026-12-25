package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"mime"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	events "github.com/mercadoalex/titanops/shared/titanops-events"
)

var (
	moduleIDRe   = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)
	actionIDRe   = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	outcomeRe    = regexp.MustCompile(`^[a-z_]{1,32}$`)
	actionTypeRe = regexp.MustCompile(`^[\x20-\x7e]{1,64}$`)
)

// maxRepeatedValues is the most values a repeated filter parameter may carry.
const maxRepeatedValues = 10

// PlatformInfo is the body of GET /v1/info.
type PlatformInfo struct {
	Platform   string          `json:"platform"`
	Version    string          `json:"version"`
	Cluster    string          `json:"cluster"`
	Components map[string]bool `json:"components"`
}

// SetInfoProvider sets the function that supplies GET /v1/info. The gateway does not
// know the platform version, the cluster id or which components run, so the process
// that owns them provides this. Until it is set, GET /v1/info answers 503 not_ready.
func (g *Gateway) SetInfoProvider(f func(context.Context) PlatformInfo) { g.info = f }

// SetReady states whether the process finished starting and may take traffic. GET /readyz
// answers 503 not_ready until it is true, and again once the process sets it back to false
// at the start of a shutdown. A new gateway is not ready.
func (g *Gateway) SetReady(v bool) { g.ready.Store(v) }

// Ready reports the value last given to SetReady.
func (g *Gateway) Ready() bool { return g.ready.Load() }

// v1Livez answers GET /livez. It needs no authentication and reveals nothing: a fixed
// body, whatever the state of the platform.
func (g *Gateway) v1Livez(w http.ResponseWriter, _ *http.Request) {
	writeProbeOK(w)
}

// v1Readyz answers GET /readyz: 200 once SetReady(true), else a 503 problem with a fixed
// text that names no component.
func (g *Gateway) v1Readyz(w http.ResponseWriter, r *http.Request) {
	if !g.ready.Load() {
		writeProblem(w, r, http.StatusServiceUnavailable, CodeNotReady, "The platform is not ready to serve.")
		return
	}
	writeProbeOK(w)
}

func writeProbeOK(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, "ok")
}

// SetBehindTLSProxy states that an ingress or mesh terminates TLS, so responses carry
// Strict-Transport-Security. NewGateway reads TITANOPS_GATEWAY_BEHIND_TLS_PROXY.
func (g *Gateway) SetBehindTLSProxy(v bool) { g.behindTLS = v }

// v1Route is one row of the /v1 route table. The table is the code side of
// api/openapi/titanops-v1.yaml: the conformance test compares the two.
type v1Route struct {
	Method      string
	Path        string // mux pattern
	OperationID string
	Scope       string // required scope. Empty only for a Public route
	Public      bool   // no authentication (probes)
	Planned     bool   // x-status: planned. Answers 501
	handle      func(*Gateway, http.ResponseWriter, *http.Request)
}

// v1Routes returns the route table.
func v1Routes() []v1Route {
	return []v1Route{
		{Method: "GET", Path: "/livez", OperationID: "getLivez", Public: true, handle: (*Gateway).v1Livez},
		{Method: "GET", Path: "/readyz", OperationID: "getReadyz", Public: true, handle: (*Gateway).v1Readyz},
		{Method: "GET", Path: "/v1/info", OperationID: "getInfo", Scope: ScopeHealthRead, handle: (*Gateway).v1Info},
		{Method: "GET", Path: "/v1/modules/health", OperationID: "listModuleHealth", Scope: ScopeHealthRead, handle: (*Gateway).v1ModuleHealth},
		{Method: "GET", Path: "/v1/incidents", OperationID: "listIncidents", Scope: ScopeIncidentsRead, handle: (*Gateway).v1ListIncidents},
		{Method: "GET", Path: "/v1/incidents/{incident_id}", OperationID: "getIncident", Scope: ScopeIncidentsRead, Planned: true},
		{Method: "GET", Path: "/v1/actions", OperationID: "listActions", Scope: ScopeActionsRead, handle: (*Gateway).v1ListActions},
		{Method: "POST", Path: "/v1/actions", OperationID: "proposeAction", Scope: ScopeActionsPropose, Planned: true},
		{Method: "GET", Path: "/v1/actions/{action_id}", OperationID: "getAction", Scope: ScopeActionsRead, Planned: true},
		{Method: "GET", Path: "/v1/actions/{action_id}/explanation", OperationID: "getActionExplanation", Scope: ScopeActionsRead, handle: (*Gateway).v1Explanation},
		{Method: "POST", Path: "/v1/actions/{action_id}/approve", OperationID: "approveAction", Scope: ScopeActionsApprove, handle: (*Gateway).v1Approve},
		{Method: "POST", Path: "/v1/actions/{action_id}/reject", OperationID: "rejectAction", Scope: ScopeActionsReject, handle: (*Gateway).v1Reject},
		{Method: "POST", Path: "/v1/actions/{action_id}/undo", OperationID: "undoAction", Scope: ScopeActionsUndo, Planned: true},
		{Method: "POST", Path: "/v1/modules/{module_id}/pause", OperationID: "pauseModule", Scope: ScopeModulesPause, handle: (*Gateway).v1Pause},
		{Method: "POST", Path: "/v1/modules/{module_id}/resume", OperationID: "resumeModule", Scope: ScopeModulesResume, handle: (*Gateway).v1Resume},
		{Method: "GET", Path: "/v1/audit-entries", OperationID: "listAuditEntries", Scope: ScopeAuditRead, handle: (*Gateway).v1ListAudit},
		{Method: "GET", Path: "/v1/integrations/ollinai", OperationID: "getOllinAI", Scope: ScopeIntegrationsRead, handle: (*Gateway).v1OllinAI},
		{Method: "GET", Path: "/v1/events", OperationID: "listEvents", Scope: ScopeEventsRead, Planned: true},
		{Method: "GET", Path: "/v1/events/{event_id}", OperationID: "getEvent", Scope: ScopeEventsRead, Planned: true},
	}
}

// inner is the part of a route that runs after authentication and authorization.
func (rt v1Route) inner(g *Gateway) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if rt.Planned {
			writeProblem(w, r, http.StatusNotImplemented, CodeNotImplemented, "This route is planned and not implemented yet.")
			return
		}
		rt.handle(g, w, r)
	})
}

// stateChanging reports whether the route is a built POST. Those need an Idempotency-Key.
// Planned POST routes serve nothing yet, so they do not check it.
func (rt v1Route) stateChanging() bool { return rt.Method == http.MethodPost && !rt.Planned }

// secured is the route behind authentication and its scope check. A Public route has
// neither. A Planned route needs a valid token and no scope: it serves nothing, so there
// is nothing to authorize, and a scope that no token holds yet (actions:propose) must
// not hide the documented 501.
func (rt v1Route) secured(g *Gateway) http.Handler {
	h := rt.inner(g)
	if rt.stateChanging() {
		h = g.idempotent(rt.Path, h)
	}
	switch {
	case rt.Public:
	case rt.Planned:
		h = g.auth.requireScope("", h)
	case rt.Method == http.MethodPost:
		h = g.auth.requireScopeAudited(rt.Scope, rt.auditDenied(g), h)
	default:
		h = g.auth.requireScope(rt.Scope, h)
	}
	return h
}

// auditDenied returns the function that records a write denied for lack of scope. The
// action type is the verb the success entries use (approve, reject, pause, resume). The
// module comes from the path or from the action the path names. When neither is known
// it is "gateway", because the spec requires a module id on every entry.
func (rt v1Route) auditDenied(g *Gateway) func(http.ResponseWriter, *http.Request, Identity) {
	verb := rt.Scope[strings.IndexByte(rt.Scope, ':')+1:]
	return func(w http.ResponseWriter, r *http.Request, id Identity) {
		module := r.PathValue("module_id")
		if !moduleIDRe.MatchString(module) {
			module = ""
			if aid := r.PathValue("action_id"); actionIDRe.MatchString(aid) {
				if act, ok := g.actions.Get(r.Context(), aid); ok && moduleIDRe.MatchString(act.Module) {
					module = act.Module
				}
			}
		}
		if module == "" {
			module = "gateway"
		}
		g.audit.RecordDenied(r.Context(), id.ID, rt.Scope, verb, module, w.Header().Get(requestIDHeader))
	}
}

// routeGroup is the routes that share one path and differ by method.
type routeGroup struct {
	Path   string
	Routes []v1Route
}

// v1Groups groups the route table by path, in table order.
func v1Groups() []routeGroup {
	var groups []routeGroup
	for _, rt := range v1Routes() {
		found := false
		for i := range groups {
			if groups[i].Path == rt.Path {
				groups[i].Routes = append(groups[i].Routes, rt)
				found = true
			}
		}
		if !found {
			groups = append(groups, routeGroup{Path: rt.Path, Routes: []v1Route{rt}})
		}
	}
	return groups
}

// chain builds the handler of a path: common headers, URI and CORS checks, method
// selection (405 with Allow), then authentication and the scope check of the route
// the method selects.
func (gr routeGroup) chain(g *Gateway) http.Handler {
	return gr.chainWith(g, func(rt v1Route) http.Handler { return rt.secured(g) })
}

// chainWith is chain with the per-route handler supplied by the caller. The tests use it
// to build a gateway with a guard removed and prove that the conformance checks fail.
func (gr routeGroup) chainWith(g *Gateway, route func(v1Route) http.Handler) http.Handler {
	byMethod := make(map[string]http.Handler, len(gr.Routes))
	methods := make([]string, 0, len(gr.Routes))
	for _, rt := range gr.Routes {
		byMethod[rt.Method] = route(rt)
		methods = append(methods, rt.Method)
	}
	allow := strings.Join(methods, ", ")
	return g.v1Base(allow, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h, ok := byMethod[r.Method]
		if !ok {
			w.Header().Set("Allow", allow)
			writeProblem(w, r, http.StatusMethodNotAllowed, CodeMethodNotAllowed, "This route does not accept that method.")
			return
		}
		h.ServeHTTP(w, r)
	}))
}

// legacyRoute is an /api/* alias kept until LegacySunset.
type legacyRoute struct {
	Path      string
	Min       Role
	Successor string // Link header value
}

// legacyRoutes maps each legacy path to its /v1 successor. Templates are percent-encoded
// so the Link value stays a valid URI reference.
var legacyRoutes = []legacyRoute{
	{"/api/health", RoleViewer, `</v1/modules/health>; rel="successor-version"`},
	{"/api/actions", RoleViewer, `</v1/actions>; rel="successor-version"`},
	{"/api/correlations", RoleViewer, `</v1/incidents>; rel="successor-version"`},
	{"/api/overrides", RoleOperator, `</v1/actions/%7Baction_id%7D/approve>; rel="successor-version", ` +
		`</v1/actions/%7Baction_id%7D/reject>; rel="successor-version", ` +
		`</v1/modules/%7Bmodule_id%7D/pause>; rel="successor-version", ` +
		`</v1/modules/%7Bmodule_id%7D/resume>; rel="successor-version"`},
	{"/api/audit", RoleViewer, `</v1/audit-entries>; rel="successor-version"`},
	{"/api/explain/", RoleViewer, `</v1/actions/%7Baction_id%7D/explanation>; rel="successor-version"`},
	{"/api/ollinai", RoleViewer, `</v1/integrations/ollinai>; rel="successor-version"`},
}

// ---- request helpers ----

// query collects validation errors while a handler reads its query parameters.
type query struct {
	r    *http.Request
	vals map[string][]string
	errs []FieldError
}

func newQuery(r *http.Request, allowed ...string) *query {
	q := &query{r: r, vals: r.URL.Query()}
	ok := make(map[string]bool, len(allowed))
	for _, a := range allowed {
		ok[a] = true
	}
	for k := range q.vals {
		if !ok[k] {
			// The name is attacker-controlled, so it is not echoed.
			q.fail("query", "unknown_parameter", "A query parameter is not defined for this route.")
			break
		}
	}
	return q
}

func (q *query) fail(field, code, detail string) {
	q.errs = append(q.errs, FieldError{Field: field, Code: code, Detail: detail})
}

// single returns the one value of name, or "" and false when absent.
func (q *query) single(name string) (string, bool) {
	v := q.vals[name]
	switch len(v) {
	case 0:
		return "", false
	case 1:
		if v[0] == "" {
			q.fail(name, "invalid_value", "must not be empty")
			return "", false
		}
		return v[0], true
	default:
		q.fail(name, "repeated", "must not be repeated")
		return "", false
	}
}

func (q *query) timeValue(name string) (time.Time, bool) {
	s, ok := q.single(name)
	if !ok {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		q.fail(name, "invalid_value", "must be an RFC 3339 timestamp")
		return time.Time{}, false
	}
	return t.UTC(), true
}

func (q *query) enum(name, def string, allowed ...string) string {
	s, ok := q.single(name)
	if !ok {
		return def
	}
	for _, a := range allowed {
		if s == a {
			return s
		}
	}
	q.fail(name, "invalid_value", "is not one of the allowed values")
	return def
}

func (q *query) text(name string, re *regexp.Regexp) (string, bool) {
	s, ok := q.single(name)
	if !ok {
		return "", false
	}
	if !re.MatchString(s) {
		q.fail(name, "invalid_value", "has an invalid format")
		return "", false
	}
	return s, true
}

// list reads a parameter that may repeat, at most maxRepeatedValues times.
func (q *query) list(name string, re *regexp.Regexp) []string {
	v := q.vals[name]
	if len(v) == 0 {
		return nil
	}
	if len(v) > maxRepeatedValues {
		q.fail(name, "too_many_values", "at most 10 values")
		return nil
	}
	for _, s := range v {
		if !re.MatchString(s) {
			q.fail(name, "invalid_value", "has an invalid format")
			return nil
		}
	}
	return v
}

func (q *query) intRange(name string, lo, hi int) (int, bool) {
	s, ok := q.single(name)
	if !ok {
		return 0, false
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < lo || n > hi {
		q.fail(name, "out_of_range", "must be an integer between "+strconv.Itoa(lo)+" and "+strconv.Itoa(hi))
		return 0, false
	}
	return n, true
}

// ok writes a 400 when a parameter was invalid and reports whether the handler goes on.
func (q *query) ok(w http.ResponseWriter) bool {
	if len(q.errs) == 0 {
		return true
	}
	writeProblem(w, q.r, http.StatusBadRequest, CodeValidationFailed, "One or more query parameters are invalid.", withFieldErrors(q.errs))
	return false
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// decisionRequest is the optional body of approve, reject, pause and resume.
type decisionRequest struct {
	Reason string `json:"reason"`
}

// readBody reads the request body up to maxBodyBytes. It writes a 413 or 400 and
// returns false on failure.
func readBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	if r.Body == nil || r.Body == http.NoBody {
		return nil, true
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeProblem(w, r, http.StatusRequestEntityTooLarge, CodeBodyTooLarge, "The request body is larger than 16384 bytes.")
			return nil, false
		}
		writeProblem(w, r, http.StatusBadRequest, CodeMalformedBody, "The request body could not be read.")
		return nil, false
	}
	return raw, true
}

// readDecision reads the optional JSON body of a state-changing route. It enforces the
// size limit (413), the media type (415), UTF-8, no unknown fields and no trailing data.
// It reports whether the handler goes on.
func readDecision(w http.ResponseWriter, r *http.Request) bool {
	raw, ok := readBody(w, r)
	if !ok {
		return false
	}
	if len(raw) == 0 {
		return true
	}
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		writeProblem(w, r, http.StatusUnsupportedMediaType, CodeUnsupportedMedia, "The request body must be application/json.")
		return false
	}
	if !utf8.Valid(raw) {
		writeProblem(w, r, http.StatusBadRequest, CodeMalformedBody, "The request body is not valid UTF-8.")
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var req decisionRequest
	if err := dec.Decode(&req); err != nil {
		// The decoder error can quote a key or value from the body, so it is not echoed.
		if strings.HasPrefix(err.Error(), "json: unknown field") {
			writeProblem(w, r, http.StatusBadRequest, CodeUnknownField, "The request body has a field that this route does not define.")
			return false
		}
		writeProblem(w, r, http.StatusBadRequest, CodeMalformedBody, "The request body is not valid JSON for this route.")
		return false
	}
	if _, err := dec.Token(); err != io.EOF {
		writeProblem(w, r, http.StatusBadRequest, CodeMalformedBody, "The request body has data after the JSON value.")
		return false
	}
	if utf8.RuneCountInString(req.Reason) > 1024 {
		writeProblem(w, r, http.StatusBadRequest, CodeValidationFailed, "The request body is invalid.",
			withFieldErrors([]FieldError{{Field: "reason", Code: "too_long", Detail: "at most 1024 characters"}}))
		return false
	}
	return true
}

// writeV1JSON writes a /v1 JSON response.
func writeV1JSON(w http.ResponseWriter, status int, data interface{}) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

// ---- response shapes ----

// confidencePercent converts the 0 to 1 confidence of an action to the integer 0 to 100
// that /v1 uses everywhere. The conversion happens only at this edge.
func confidencePercent(f float64) int {
	if math.IsNaN(f) {
		return 0
	}
	n := int(math.Round(f * 100))
	if n < 0 {
		return 0
	}
	if n > 100 {
		return 100
	}
	return n
}

func utc(t time.Time) time.Time { return t.UTC() }

type v1ModuleHealth struct {
	Module    string    `json:"module"`
	State     string    `json:"state"`
	Message   string    `json:"message,omitempty"`
	LastCheck time.Time `json:"last_check"`
}

type v1Incident struct {
	ID                string    `json:"id"`
	Modules           []string  `json:"modules"`
	Confidence        int       `json:"confidence"`
	Narrative         string    `json:"narrative"`
	MatchedAttributes []string  `json:"matched_attributes"`
	DetectedAt        time.Time `json:"detected_at"`
	ActionTaken       bool      `json:"action_taken"`
	ActionOutcome     string    `json:"action_outcome,omitempty"`
}

type v1Action struct {
	ID         string         `json:"id"`
	Module     string         `json:"module"`
	ActionType string         `json:"action_type"`
	Confidence int            `json:"confidence"`
	Reasoning  ReasoningChain `json:"reasoning"`
	Outcome    string         `json:"outcome"`
	Time       time.Time      `json:"time"`
	OverrideBy string         `json:"override_by,omitempty"`
}

type v1Explanation struct {
	ActionID   string         `json:"action_id"`
	Module     string         `json:"module"`
	Confidence int            `json:"confidence"`
	Reasoning  ReasoningChain `json:"reasoning"`
	Outcome    string         `json:"outcome"`
	Timestamp  time.Time      `json:"timestamp"`
}

type v1AuditEntry struct {
	Time         time.Time `json:"time"`
	Module       string    `json:"module"`
	ActionType   string    `json:"action_type"`
	TriggerEvent string    `json:"trigger_event"`
	Confidence   int       `json:"confidence"`
	Reasoning    string    `json:"reasoning"`
	Outcome      string    `json:"outcome"`
	Identity     string    `json:"identity,omitempty"`
	RequestID    string    `json:"request_id,omitempty"`
}

type v1Deployment struct {
	Service     string   `json:"service"`
	CommitSHA   string   `json:"commit_sha"`
	Deployer    string   `json:"deployer"`
	RiskScore   int      `json:"risk_score"`
	RiskFactors []string `json:"risk_factors"`
	Time        string   `json:"time"`
}

type v1OllinAI struct {
	RecentDeployments []v1Deployment `json:"recent_deployments"`
	DORAMetrics       *DORAMetrics   `json:"dora_metrics"`
}

type v1ModuleControl struct {
	Module   string `json:"module"`
	Paused   bool   `json:"paused"`
	PausedBy string `json:"paused_by,omitempty"`
}

type items struct {
	Items interface{} `json:"items"`
}

// pagedItems is the envelope of a paginated collection. next_cursor is absent on the last page.
type pagedItems struct {
	Items      interface{} `json:"items"`
	NextCursor string      `json:"next_cursor,omitempty"`
}

// servePage writes the page of out that the request asks for. pos holds the position of
// each item of out, in the same order.
func servePage[T any](g *Gateway, w http.ResponseWriter, r *http.Request, route string, desc bool, p pageParams, out []T, pos []pageItem) {
	start, end, next, ok := g.pageWindow(w, r, route, desc, p, pos)
	if !ok {
		return
	}
	writeV1JSON(w, http.StatusOK, pagedItems{Items: out[start:end], NextCursor: next})
}

func toV1Action(a AutonomousAction) v1Action {
	return v1Action{
		ID: a.ID, Module: a.Module, ActionType: a.ActionType,
		Confidence: confidencePercent(a.Confidence), Reasoning: a.Reasoning,
		Outcome: a.Outcome, Time: utc(a.Timestamp), OverrideBy: a.OverrideBy,
	}
}

// legacyHealthStatus maps a health state of the port to the words of the legacy /api/health.
func legacyHealthStatus(state string) string {
	switch state {
	case HealthStateHealthy:
		return "operational"
	case HealthStateDegraded:
		return "degraded"
	default:
		return "unavailable"
	}
}

// maxHealthMessage is the maxLength of ModuleHealth.message in the OpenAPI file.
const maxHealthMessage = 512

func truncateRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// ---- handlers ----

func (g *Gateway) v1Info(w http.ResponseWriter, r *http.Request) {
	if !newQuery(r).ok(w) {
		return
	}
	if g.info == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, CodeNotReady, "Platform information is not available.")
		return
	}
	info := g.info(r.Context())
	if info.Components == nil {
		info.Components = map[string]bool{}
	}
	writeV1JSON(w, http.StatusOK, info)
}

func (g *Gateway) v1ModuleHealth(w http.ResponseWriter, r *http.Request) {
	if !newQuery(r).ok(w) {
		return
	}
	if g.healthSource == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, CodeNotReady, "Module health is not available.")
		return
	}
	records, err := g.healthSource.ListModuleHealth(r.Context())
	if err != nil {
		writeProblem(w, r, http.StatusServiceUnavailable, CodeNotReady, "Module health is not available.")
		return
	}
	out := []v1ModuleHealth{}
	for _, m := range records {
		out = append(out, v1ModuleHealth{
			Module: m.Module, State: m.State, Message: truncateRunes(m.Message, maxHealthMessage), LastCheck: utc(m.LastCheck),
		})
	}
	writeV1JSON(w, http.StatusOK, items{out})
}

func (g *Gateway) v1ListIncidents(w http.ResponseWriter, r *http.Request) {
	if !g.cursorsOrProblem(w, r) {
		return
	}
	q := newQuery(r, "page_size", "cursor", "sort", "detected_after", "module", "min_confidence")
	page := q.pageParams()
	order := q.enum("sort", "-detected_at", "detected_at", "-detected_at", "confidence", "-confidence")
	after, hasAfter := q.timeValue("detected_after")
	mods := q.list("module", moduleIDRe)
	minConf, hasMin := q.intRange("min_confidence", 0, 100)
	if !q.ok(w) {
		return
	}

	iq := IncidentQuery{Sort: IncidentSort(order), Modules: mods}
	if hasAfter {
		iq.After = after
	}
	if hasMin {
		iq.MinConfidence = minConf
	}
	res, err := g.incidents.ListIncidents(r.Context(), iq)
	if err != nil {
		// The error can name internals (hosts, SQL). It goes to the log, never to the client.
		log.Printf("gateway: list incidents failed: %v", err)
		w.Header().Set("Retry-After", "5")
		writeProblem(w, r, http.StatusServiceUnavailable, CodeNotReady, "Incidents are not available right now.")
		return
	}
	out := make([]v1Incident, 0, len(res.Items))
	pos := make([]pageItem, 0, len(res.Items))
	for _, rec := range res.Items {
		in := FromIncident(rec.Incident, rec.Extra)
		attrs := in.MatchedAttrs
		if attrs == nil {
			attrs = []string{}
		}
		out = append(out, v1Incident{
			ID: in.IncidentID, Modules: in.Modules, Confidence: in.Confidence, Narrative: in.Narrative,
			MatchedAttributes: attrs, DetectedAt: utc(in.DetectedAt), ActionTaken: in.ActionTaken,
			ActionOutcome: in.ActionOutcome,
		})
		pos = append(pos, pageItem{Key: recordKey(rec, iq.normalized().Sort), ID: in.IncidentID})
	}
	servePage(g, w, r, "listIncidents", order[0] == '-', page, out, pos)
}

func anyShared(want, have []string) bool {
	for _, w := range want {
		if contains(have, w) {
			return true
		}
	}
	return false
}

func (g *Gateway) v1ListActions(w http.ResponseWriter, r *http.Request) {
	if !g.cursorsOrProblem(w, r) {
		return
	}
	q := newQuery(r, "page_size", "cursor", "sort", "time_after", "module", "outcome")
	page := q.pageParams()
	order := q.enum("sort", "-time", "time", "-time")
	after, hasAfter := q.timeValue("time_after")
	mods := q.list("module", moduleIDRe)
	outcomes := q.list("outcome", outcomeRe)
	if !q.ok(w) {
		return
	}

	out := []v1Action{}
	for _, a := range g.actions.Recent(r.Context(), 0, time.Time{}) {
		if hasAfter && !a.Timestamp.After(after) {
			continue
		}
		if len(mods) > 0 && !contains(mods, a.Module) {
			continue
		}
		if len(outcomes) > 0 && !contains(outcomes, a.Outcome) {
			continue
		}
		out = append(out, toV1Action(a))
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Time.Equal(b.Time) {
			return a.ID < b.ID
		}
		if order == "-time" {
			return a.Time.After(b.Time)
		}
		return a.Time.Before(b.Time)
	})
	pos := make([]pageItem, len(out))
	for i, a := range out {
		pos[i] = pageItem{Key: a.Time.UnixNano(), ID: a.ID}
	}
	servePage(g, w, r, "listActions", order == "-time", page, out, pos)
}

// actionID reads and validates the action_id path value. It writes the problem and
// returns false on a malformed id.
func actionID(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := r.PathValue("action_id")
	if !actionIDRe.MatchString(id) {
		writeProblem(w, r, http.StatusBadRequest, CodeInvalidID, "The action id has an invalid format.")
		return "", false
	}
	return id, true
}

func (g *Gateway) v1Explanation(w http.ResponseWriter, r *http.Request) {
	if !newQuery(r).ok(w) {
		return
	}
	id, ok := actionID(w, r)
	if !ok {
		return
	}
	a, found := g.actions.Get(r.Context(), id)
	if !found {
		writeProblem(w, r, http.StatusNotFound, CodeNotFound, "The action does not exist.")
		return
	}
	etag := actionETag(a)
	if ifNoneMatchHit(r.Header.Get("If-None-Match"), etag) {
		notModified(w, etag)
		return
	}
	w.Header().Set("ETag", etag)
	writeV1JSON(w, http.StatusOK, v1Explanation{
		ActionID: a.ID, Module: a.Module, Confidence: confidencePercent(a.Confidence),
		Reasoning: a.Reasoning, Outcome: a.Outcome, Timestamp: utc(a.Timestamp),
	})
}

// errPrecondition is the internal signal that a precheck wrote or will write a problem.
var errPrecondition = errors.New("precondition")

// decide runs approve or reject (op is "approve" or "reject"). The operator is the authenticated identity: the body has
// no operator field. The idempotency layer has already required Idempotency-Key. If-Match
// is required for approve (428 when missing) and checked when present on reject, so
// nobody decides on an action other than the one they read (412 on a mismatch). The check
// and the change run under the override store decide lock, so two requests with the same ETag cannot both pass.
func (g *Gateway) decide(w http.ResponseWriter, r *http.Request, requireIfMatch bool, op string) {
	if !newQuery(r).ok(w) {
		return
	}
	id, ok := actionID(w, r)
	if !ok {
		return
	}
	identity, ok := IdentityFrom(r.Context())
	if !ok {
		writeProblem(w, r, http.StatusUnauthorized, CodeUnauthenticated, "A valid bearer token is required.")
		return
	}
	if !readDecision(w, r) {
		return
	}
	ifMatch := r.Header.Values("If-Match")
	if len(ifMatch) > 1 || (len(ifMatch) == 1 && len(ifMatch[0]) > 128) {
		writeProblem(w, r, http.StatusBadRequest, CodeValidationFailed, "The If-Match header is invalid.",
			withFieldErrors([]FieldError{{Field: "If-Match", Code: "invalid_value", Detail: "must be present once and at most 128 characters"}}))
		return
	}

	// The If-Match check and the change run together under the decide lock of the
	// override store, which the legacy route shares. Two requests with the same ETag
	// cannot both pass, and the state machine refuses a decision on a decided action.
	var refusal func()
	err := g.overrides.Decide(r.Context(), id, identity.ID, op, "operator override", func(cur AutonomousAction) error {
		switch {
		case len(ifMatch) == 0 && requireIfMatch:
			refusal = func() {
				writeProblem(w, r, http.StatusPreconditionRequired, CodePreconditionRequired, "The If-Match header with the ETag of the action is required.")
			}
			return errPrecondition
		case len(ifMatch) == 1 && !ifMatchOK(ifMatch[0], actionETag(cur)):
			refusal = func() {
				writeProblem(w, r, http.StatusPreconditionFailed, CodePreconditionFailed, "The action changed since it was read. Read it again.")
			}
			return errPrecondition
		}
		return nil
	})
	switch {
	case err == nil:
	case errors.Is(err, errPrecondition):
		refusal()
		return
	case errors.Is(err, ErrActionNotPending):
		writeProblem(w, r, http.StatusConflict, CodeStateConflict, "The action was already decided and cannot change.")
		return
	default:
		// The store error text is not returned.
		writeProblem(w, r, http.StatusNotFound, CodeNotFound, "The action does not exist.")
		return
	}
	a, _ := g.actions.Get(r.Context(), id)
	w.Header().Set("ETag", actionETag(a))
	writeV1JSON(w, http.StatusOK, toV1Action(a))
}

func (g *Gateway) v1Approve(w http.ResponseWriter, r *http.Request) {
	g.decide(w, r, true, "approve")
}

func (g *Gateway) v1Reject(w http.ResponseWriter, r *http.Request) {
	g.decide(w, r, false, "reject")
}

// control runs pause or resume on a module.
func (g *Gateway) control(w http.ResponseWriter, r *http.Request, op func(context.Context, string, string) error) {
	if !newQuery(r).ok(w) {
		return
	}
	module := r.PathValue("module_id")
	if !moduleIDRe.MatchString(module) {
		writeProblem(w, r, http.StatusBadRequest, CodeInvalidID, "The module id has an invalid format.")
		return
	}
	identity, ok := IdentityFrom(r.Context())
	if !ok {
		writeProblem(w, r, http.StatusUnauthorized, CodeUnauthenticated, "A valid bearer token is required.")
		return
	}
	if !readDecision(w, r) {
		return
	}
	if _, known := events.DefaultModules[module]; !known {
		writeProblem(w, r, http.StatusNotFound, CodeNotFound, "The module does not exist.")
		return
	}
	if err := op(r.Context(), module, identity.ID); err != nil {
		writeProblem(w, r, http.StatusInternalServerError, CodeInternalError, "The operation failed.")
		return
	}
	by, paused := g.overrides.PausedBy(r.Context(), module)
	writeV1JSON(w, http.StatusOK, v1ModuleControl{Module: module, Paused: paused, PausedBy: by})
}

func (g *Gateway) v1Pause(w http.ResponseWriter, r *http.Request) {
	g.control(w, r, g.overrides.PauseModule)
}

func (g *Gateway) v1Resume(w http.ResponseWriter, r *http.Request) {
	g.control(w, r, g.overrides.ResumeModule)
}

func (g *Gateway) v1ListAudit(w http.ResponseWriter, r *http.Request) {
	if !g.cursorsOrProblem(w, r) {
		return
	}
	q := newQuery(r, "page_size", "cursor", "sort", "time_after", "module", "action_type")
	page := q.pageParams()
	order := q.enum("sort", "-time", "time", "-time")
	after, hasAfter := q.timeValue("time_after")
	module, _ := q.text("module", moduleIDRe)
	actionType, _ := q.text("action_type", actionTypeRe)
	if !q.ok(w) {
		return
	}

	// The tie-break id is the entry's own Seq, assigned by the audit store. It rises
	// monotonically and does not change when other entries are evicted, so a cursor held
	// across an eviction neither repeats nor skips a row. The eviction marker is Seq 0.
	// It is zero padded so that the text order is the numeric order.
	type row struct {
		seq   uint64
		entry v1AuditEntry
	}
	var rows []row
	for _, e := range g.audit.Query(r.Context(), AuditFilter{Module: module, ActionType: actionType}) {
		if hasAfter && !e.Timestamp.After(after) {
			continue
		}
		rows = append(rows, row{e.Seq, v1AuditEntry{
			Time: utc(e.Timestamp), Module: e.Module, ActionType: e.ActionType,
			TriggerEvent: e.TriggerEvent, Confidence: confidencePercent(e.Confidence),
			Reasoning: e.Reasoning, Outcome: e.Outcome, Identity: e.OperatorID, RequestID: e.RequestID,
		}})
	}
	// Ties keep the order they were recorded in (sequence ascending), in both directions.
	sort.SliceStable(rows, func(i, j int) bool {
		if order == "-time" {
			return rows[i].entry.Time.After(rows[j].entry.Time)
		}
		return rows[i].entry.Time.Before(rows[j].entry.Time)
	})
	out := make([]v1AuditEntry, len(rows))
	pos := make([]pageItem, len(rows))
	for i, rw := range rows {
		out[i] = rw.entry
		pos[i] = pageItem{Key: rw.entry.Time.UnixNano(), ID: fmt.Sprintf("%012d", rw.seq)}
	}
	// The store is capped (docs/api-standard.md section 15). The total makes eviction visible.
	w.Header().Set(auditEvictedHeader, strconv.FormatUint(g.audit.Evicted(), 10))
	servePage(g, w, r, "listAuditEntries", order == "-time", page, out, pos)
}

func (g *Gateway) v1OllinAI(w http.ResponseWriter, r *http.Request) {
	if !newQuery(r).ok(w) {
		return
	}
	deps := []v1Deployment{}
	for _, d := range g.ollinai.RecentDeployments(r.Context(), 10) {
		factors := d.RiskFactors
		if factors == nil {
			factors = []string{}
		}
		deps = append(deps, v1Deployment{
			Service: d.Service, CommitSHA: d.CommitSHA, Deployer: d.Deployer,
			RiskScore: d.RiskScore, RiskFactors: factors, Time: d.Timestamp,
		})
	}
	writeV1JSON(w, http.StatusOK, v1OllinAI{RecentDeployments: deps, DORAMetrics: g.ollinai.GetDORAMetrics(r.Context())})
}

// v1NotFound answers every /v1 path that is not in the route table.
func (g *Gateway) v1NotFound() http.Handler {
	return g.v1Base("GET", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeProblem(w, r, http.StatusNotFound, CodeNotFound, "The route does not exist.")
	}))
}
