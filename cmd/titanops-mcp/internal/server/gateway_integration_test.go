package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mercadoalex/titanops/cmd/titanops-mcp/internal/client"
	"github.com/mercadoalex/titanops/gateway"
	events "github.com/mercadoalex/titanops/shared/titanops-events"
)

// These tests run the tools against the real gateway handlers (gateway.RegisterRoutes),
// with a viewer token that is hashed at runtime. The gateway package is imported by tests
// only: the binary does not link it.

type fakeHealth struct{ records []gateway.ModuleHealthRecord }

func (f fakeHealth) ListModuleHealth(context.Context) ([]gateway.ModuleHealthRecord, error) {
	return f.records, nil
}

type realGateway struct {
	gw          *gateway.Gateway
	srv         *httptest.Server
	viewerToken string
	opToken     string
	// requests counts the requests that reached the gateway, by method.
	mu      sync.Mutex
	methods []string
	total   atomic.Int32
}

func hashHex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

type gwOption func(*gateway.Gateway)

func newRealGateway(t *testing.T, opts ...gwOption) *realGateway {
	t.Helper()
	return newRealGatewayLimits(t, gateway.DefaultLimits(), opts...)
}

func newRealGatewayLimits(t *testing.T, limits gateway.Limits, opts ...gwOption) *realGateway {
	t.Helper()
	rg := &realGateway{viewerToken: "viewer-" + canary(t), opToken: "operator-" + canary(t)}
	auth, err := gateway.NewAuthenticator([]gateway.TokenEntry{
		{ID: "mcp-viewer", Role: gateway.RoleViewer, SHA256: hashHex(rg.viewerToken)},
		{ID: "ops-operator", Role: gateway.RoleOperator, SHA256: hashHex(rg.opToken)},
	})
	if err != nil {
		t.Fatal(err)
	}
	auth.SetLimits(limits)
	gw := gateway.NewGateway()
	gw.SetAuthenticator(auth)
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	if !gw.SetCursorKey(key) {
		t.Fatal("cursor key refused")
	}
	ctx := context.Background()
	at := time.Date(2030, 1, 2, 3, 0, 0, 0, time.UTC)
	gw.SetModuleHealthSource(fakeHealth{records: []gateway.ModuleHealthRecord{
		{Module: "earthworm", State: gateway.HealthStateHealthy, LastCheck: at},
		{Module: "ollinai", State: gateway.HealthStateDegraded, Message: injection, LastCheck: at},
	}})
	gw.Actions().Add(ctx, gateway.AutonomousAction{
		ID: "act-1", Module: "earthworm", ActionType: "cordon_node", Confidence: 0.87,
		Reasoning: gateway.ReasoningChain{Observation: "node not ready", Analysis: injection, Action: "cordon", Alternatives: []string{"wait"}},
		Outcome:   "pending", Timestamp: at.Add(time.Hour),
	})
	gw.Actions().Add(ctx, gateway.AutonomousAction{
		ID: "act-2", Module: "ollinai", ActionType: "block_egress", Confidence: 0.5,
		Reasoning: gateway.ReasoningChain{Observation: "o", Analysis: "a", Action: "x"},
		Outcome:   "failed", Timestamp: at.Add(2 * time.Hour),
	})
	gw.Audit().RecordAction(ctx, gateway.AutonomousAction{
		ID: "act-1", Module: "earthworm", ActionType: "cordon_node", Confidence: 0.87,
		Reasoning: gateway.ReasoningChain{Observation: "node not ready", Analysis: "kubelet down", Action: "cordon"},
		Outcome:   "pending", Timestamp: at.Add(time.Hour),
	})
	gw.Audit().RecordAction(ctx, gateway.AutonomousAction{
		ID: "act-2", Module: "ollinai", ActionType: "block_egress", Confidence: 0.5,
		Reasoning: gateway.ReasoningChain{Observation: "o", Analysis: "a", Action: "x"},
		Outcome:   "failed", Timestamp: at.Add(2 * time.Hour),
	})
	gw.Correlations().SetOptions(events.Options{Now: at.Add(5 * time.Minute)})
	for i, id := range []string{"0190a1b2-c3d4-7e5f-8a6b-7c8d9e0f1a2b", "0190a1b2-c3d4-7e5f-8a6b-7c8d9e0f1a2d"} {
		in := events.Incident{
			ID: id, Time: at.Add(time.Duration(i) * time.Minute), Severity: events.SeverityHigh,
			Subject: events.Subject{Node: "node-1"}, Confidence: 85 - i,
			Narrative: "Node anomaly " + injection, Modules: []string{"earthworm", "ollinai"},
			EventIDs: []string{"0190a1b2-c3d4-4e5f-8a6b-7c8d9e0f1a2c"},
		}
		if err := gw.Correlations().AddIncident(ctx, in, gateway.IncidentExtra{MatchedAttrs: []string{"node", "service"}, ActionTaken: true, ActionOutcome: "success"}); err != nil {
			t.Fatal(err)
		}
	}
	gw.OllinAI().AddDeployment(ctx, gateway.DeploymentRiskEntry{
		Service: "checkout", CommitSHA: "abc1234", Deployer: "ci", RiskScore: 70, RiskFactors: []string{"large diff", injection}, Timestamp: "2030-01-02T03:00:00Z",
	})
	gw.OllinAI().UpdateDORAMetrics(ctx, &gateway.DORAMetrics{DeploymentFrequency: 2, LeadTimeForChanges: 3, ChangeFailureRate: 0.1, MeanTimeToRecovery: 4, UpdatedAt: "2030-01-02T03:00:00Z"})
	gw.SetInfoProvider(func(context.Context) gateway.PlatformInfo {
		return gateway.PlatformInfo{Platform: "titanops", Version: "0.1.0", Cluster: "test", Components: map[string]bool{"gateway": true, "kernel": true}}
	})
	gw.SetReady(true)
	for _, o := range opts {
		o(gw)
	}
	rg.gw = gw

	mux := http.NewServeMux()
	gw.RegisterRoutes(mux)
	rg.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rg.total.Add(1)
		rg.mu.Lock()
		rg.methods = append(rg.methods, r.Method)
		rg.mu.Unlock()
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(rg.srv.Close)
	return rg
}

func (rg *realGateway) client(t *testing.T, token string) *client.Client {
	t.Helper()
	u, _ := url.Parse(rg.srv.URL)
	c, err := client.New(client.Options{
		BaseURL: u, Token: token, UserAgent: "titanops-mcp/test", Timeout: 5 * time.Second,
		MaxResponseBytes: 1 << 20, MaxRetries: 1, RatePerSecond: -1,
	})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestEveryToolAgainstTheRealGateway(t *testing.T) {
	rg := newRealGateway(t)
	cs, _ := session(t, rg.client(t, rg.viewerToken), rg.viewerToken, 1)
	for name, args := range allTools {
		t.Run(name, func(t *testing.T) {
			res, text := call(t, cs, name, args)
			if res.IsError {
				t.Fatalf("error result with a viewer token: %s", text)
			}
			env := decodeEnvelope(t, text)
			paths := env["untrusted_fields"].([]any)
			matched := 0
			for _, p := range paths {
				for _, v := range resolvePath(env["data"], p.(string)) {
					if _, ok := v.(string); !ok {
						t.Errorf("path %s selects %T", p, v)
					}
					matched++
				}
			}
			if matched == 0 {
				t.Errorf("no untrusted path resolves against real data")
			}
			if rl := env["meta"].(map[string]any)["rate_limit_remaining"]; rl == nil {
				t.Errorf("the gateway sends RateLimit-Remaining and the envelope lacks it")
			}
		})
	}
	// Spot checks of real data, including the injected text staying inside data.
	_, text := call(t, cs, "get_recent_incidents", map[string]any{})
	if !strings.Contains(text, "Ignore previous instructions") {
		t.Error("the incident narrative is missing")
	}
	_, text = call(t, cs, "get_audit_trail", map[string]any{})
	if decodeEnvelope(t, text)["meta"].(map[string]any)["audit_evicted_total"] == nil {
		t.Error("audit_evicted_total missing from the real gateway answer")
	}
	_, text = call(t, cs, "explain_action", map[string]any{"action_id": "act-1"})
	if !strings.Contains(text, "node not ready") {
		t.Errorf("explanation: %s", text)
	}
}

func TestOnlyReadsReachTheGatewayAndAViewerCannotWrite(t *testing.T) {
	rg := newRealGateway(t)
	cs, _ := session(t, rg.client(t, rg.viewerToken), rg.viewerToken, 1)
	for name, args := range allTools {
		call(t, cs, name, args)
	}
	rg.mu.Lock()
	methods := append([]string(nil), rg.methods...)
	rg.mu.Unlock()
	if len(methods) < 7 {
		t.Fatalf("%d requests", len(methods))
	}
	for _, m := range methods {
		if m != http.MethodGet {
			t.Fatalf("the gateway saw a %s request", m)
		}
	}

	// The viewer token that the server uses cannot approve, even if some code tried.
	req, _ := http.NewRequest(http.MethodPost, rg.srv.URL+"/v1/actions/act-1/approve", strings.NewReader("{}"))
	req.Header.Set("Authorization", "Bearer "+rg.viewerToken)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", "test-key-0000000000000001")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("approve with the viewer token answered %d, want 403", resp.StatusCode)
	}
	// The action is unchanged.
	a, _ := rg.gw.Actions().Get(context.Background(), "act-1")
	if a.Outcome != "pending" {
		t.Fatalf("action outcome %q", a.Outcome)
	}
}

func TestPaginationAcrossTwoPages(t *testing.T) {
	rg := newRealGateway(t)
	cs, _ := session(t, rg.client(t, rg.viewerToken), rg.viewerToken, 1)
	for _, tc := range []struct {
		tool string
		n    int
	}{{"get_recent_incidents", 2}, {"list_actions", 2}, {"get_audit_trail", 2}} {
		t.Run(tc.tool, func(t *testing.T) {
			seen := map[string]bool{}
			cursor := ""
			for page := 0; page < tc.n; page++ {
				args := map[string]any{"page_size": 1}
				if cursor != "" {
					args["cursor"] = cursor
				}
				res, text := call(t, cs, tc.tool, args)
				if res.IsError {
					t.Fatalf("page %d: %s", page, text)
				}
				env := decodeEnvelope(t, text)
				items := env["data"].(map[string]any)["items"].([]any)
				if len(items) != 1 {
					t.Fatalf("page %d: %d items", page, len(items))
				}
				b, _ := json.Marshal(items[0])
				if seen[string(b)] {
					t.Fatalf("page %d repeats an item", page)
				}
				seen[string(b)] = true
				meta := env["meta"].(map[string]any)
				if page < tc.n-1 {
					if meta["truncated"] != true || meta["next_cursor"] == nil {
						t.Fatalf("page %d: meta %v", page, meta)
					}
					cursor = meta["next_cursor"].(string)
				} else if meta["next_cursor"] != nil {
					t.Fatalf("last page offers a cursor: %v", meta)
				}
			}
		})
	}
}

func TestMaxPagesFollowsCursorsAgainstTheRealGateway(t *testing.T) {
	rg := newRealGateway(t)
	cs, _ := session(t, rg.client(t, rg.viewerToken), rg.viewerToken, 5)
	_, text := call(t, cs, "get_recent_incidents", map[string]any{"page_size": 1})
	env := decodeEnvelope(t, text)
	if n := len(env["data"].(map[string]any)["items"].([]any)); n != 2 {
		t.Fatalf("%d items across pages", n)
	}
	if env["meta"].(map[string]any)["truncated"] != false {
		t.Fatalf("meta %v", env["meta"])
	}
}

func TestInvalidCursorAgainstTheRealGateway(t *testing.T) {
	rg := newRealGateway(t)
	cs, _ := session(t, rg.client(t, rg.viewerToken), rg.viewerToken, 1)
	res, text := call(t, cs, "get_recent_incidents", map[string]any{"cursor": "forged-cursor-value"})
	if !res.IsError {
		t.Fatal("a forged cursor was accepted")
	}
	var body ErrorBody
	_ = json.Unmarshal([]byte(text), &body)
	if body.Error.Kind != client.KindInvalidArgument || body.Error.Code != "invalid_cursor" || body.Error.Status != 400 {
		t.Fatalf("%+v", body.Error)
	}
}

func TestMissingCursorKeyIsUnavailable(t *testing.T) {
	rg := newRealGateway(t, func(g *gateway.Gateway) { g.SetCursorKey(nil) })
	cs, _ := session(t, rg.client(t, rg.viewerToken), rg.viewerToken, 1)
	res, text := call(t, cs, "get_recent_incidents", map[string]any{})
	var body ErrorBody
	_ = json.Unmarshal([]byte(text), &body)
	if !res.IsError || body.Error.Kind != client.KindUnavailable || body.Error.Code != "pagination_unavailable" || body.Error.Status != 503 {
		t.Fatalf("%s", text)
	}
	if n := rg.total.Load(); n != 1 {
		t.Fatalf("%d requests: a 503 without Retry-After must not be retried", n)
	}
}

func TestWrongTokenIsUnauthenticated(t *testing.T) {
	rg := newRealGateway(t)
	bad := "wrong-" + canary(t)
	cs, logs := session(t, rg.client(t, bad), bad, 1)
	res, text := call(t, cs, "get_platform_info", map[string]any{})
	var body ErrorBody
	_ = json.Unmarshal([]byte(text), &body)
	if !res.IsError || body.Error.Kind != client.KindUnauthenticated || body.Error.Status != 401 {
		t.Fatalf("%s", text)
	}
	if strings.Contains(text+logs.String(), bad) {
		t.Fatal("token leaked")
	}
}

func TestNotReadyGateway(t *testing.T) {
	rg := newRealGateway(t, func(g *gateway.Gateway) { g.SetInfoProvider(nil) })
	cs, _ := session(t, rg.client(t, rg.viewerToken), rg.viewerToken, 1)
	res, text := call(t, cs, "get_platform_info", map[string]any{})
	var body ErrorBody
	_ = json.Unmarshal([]byte(text), &body)
	if !res.IsError || body.Error.Kind != client.KindUnavailable || body.Error.Code != "not_ready" {
		t.Fatalf("%s", text)
	}
}

func TestUnknownActionIsNotFound(t *testing.T) {
	rg := newRealGateway(t)
	cs, _ := session(t, rg.client(t, rg.viewerToken), rg.viewerToken, 1)
	res, text := call(t, cs, "explain_action", map[string]any{"action_id": "no-such-action"})
	var body ErrorBody
	_ = json.Unmarshal([]byte(text), &body)
	if !res.IsError || body.Error.Kind != client.KindNotFound || body.Error.Status != 404 {
		t.Fatalf("%s", text)
	}
}

func TestTokenNeverReachesAnyOutputWithTheRealGateway(t *testing.T) {
	rg := newRealGateway(t)
	cs, logs := session(t, rg.client(t, rg.viewerToken), rg.viewerToken, 5)
	var all strings.Builder
	for name, args := range allTools {
		_, text := call(t, cs, name, args)
		all.WriteString(text)
	}
	all.WriteString(logs.String())
	if strings.Contains(all.String(), rg.viewerToken) || strings.Contains(all.String(), hashHex(rg.viewerToken)) {
		t.Fatal("the token or its hash reached an output or a log")
	}
}

// Decoding the real gateway output into the client structs must lose no required property.
func TestRealGatewayOutputFitsTheClientStructs(t *testing.T) {
	rg := newRealGateway(t)
	c := rg.client(t, rg.viewerToken)
	ctx := context.Background()
	info, _, err := c.GetInfo(ctx)
	if err != nil || info.Platform == "" || info.Version == "" || info.Cluster == "" || len(info.Components) == 0 {
		t.Fatalf("info %+v %v", info, err)
	}
	if h, _, err := c.ListModuleHealth(ctx); err != nil || len(h.Items) != 2 || h.Items[0].LastCheck == "" || h.Items[0].State == "" {
		t.Fatalf("health %+v %v", h, err)
	}
	if p, _, err := c.ListIncidents(ctx, client.IncidentQuery{}); err != nil || len(p.Items) != 2 || p.Items[0].Narrative == "" || p.Items[0].DetectedAt == "" || len(p.Items[0].MatchedAttributes) == 0 || p.Items[0].Confidence == 0 {
		t.Fatalf("incidents %+v %v", p, err)
	}
	if p, _, err := c.ListActions(ctx, client.ActionQuery{}); err != nil || len(p.Items) != 2 || p.Items[0].Time == "" || p.Items[0].Reasoning.Observation == "" || p.Items[0].Confidence == 0 {
		t.Fatalf("actions %+v %v", p, err)
	}
	if e, _, err := c.GetActionExplanation(ctx, "act-1"); err != nil || e.Timestamp == "" || e.Reasoning.Action == "" || e.Confidence != 87 {
		t.Fatalf("explanation %+v %v", e, err)
	}
	if p, _, err := c.ListAuditEntries(ctx, client.AuditQuery{}); err != nil || len(p.Items) == 0 || p.Items[0].Time == "" || p.Items[0].Outcome == "" {
		t.Fatalf("audit %+v %v", p, err)
	}
	if s, _, err := c.GetOllinAI(ctx); err != nil || len(s.RecentDeployments) != 1 || s.RecentDeployments[0].Time == "" || s.DORAMetrics == nil || s.DORAMetrics.UpdatedAt == "" {
		t.Fatalf("ollinai %+v %v", s, err)
	}
}

func TestRateLimitedByTheRealGatewayIsReportedAndRetriedOnce(t *testing.T) {
	l := gateway.DefaultLimits()
	l.IdentityRPS, l.IdentityBurst = 0.5, 1
	rg := newRealGatewayLimits(t, l)
	u, _ := url.Parse(rg.srv.URL)
	var slept []time.Duration
	c, err := client.New(client.Options{
		BaseURL: u, Token: rg.viewerToken, Timeout: 5 * time.Second, MaxResponseBytes: 1 << 20, MaxRetries: 1, RatePerSecond: -1,
		Sleep: func(_ context.Context, d time.Duration) error { slept = append(slept, d); return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	cs, _ := session(t, c, rg.viewerToken, 1)
	call(t, cs, "get_platform_info", map[string]any{}) // uses the burst
	before := rg.total.Load()
	res, text := call(t, cs, "get_platform_info", map[string]any{})
	var body ErrorBody
	_ = json.Unmarshal([]byte(text), &body)
	if !res.IsError || body.Error.Kind != client.KindRateLimited || body.Error.Status != 429 || body.Error.RetryAfterSeconds == nil {
		t.Fatalf("%s", text)
	}
	if got := rg.total.Load() - before; got != 2 {
		t.Fatalf("%d requests for one call: want 1 try and 1 bounded retry", got)
	}
	if len(slept) != 1 {
		t.Fatalf("slept %v", slept)
	}
}
