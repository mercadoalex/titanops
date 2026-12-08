package earthworm

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	ai "github.com/mercadoalex/titanops/shared/titanops-ai"
	k8s "github.com/mercadoalex/titanops/shared/titanops-k8s"
)

// --- helpers ---

func highScore() *mockProvider {
	return &mockProvider{
		predictFunc: func(ctx context.Context, req ai.PredictRequest) (ai.PredictResponse, error) {
			return ai.PredictResponse{Score: 0.85, Confidence: 0.9}, nil
		},
	}
}

func rsPod(name, ns string) k8s.PodInfo {
	return k8s.PodInfo{Name: name, Namespace: ns, NodeName: "node-1", Status: "Running", OwnerKind: "ReplicaSet"}
}

func agentWith(t *testing.T, cfg AgentConfig, emitter EventEmitter, client k8s.Client) *Agent {
	t.Helper()
	if cfg.NodeID == "" {
		cfg.NodeID = "node-1"
	}
	cfg.Threshold = 0.75
	cfg.RuleThresholds = DefaultRuleThresholds()
	a, err := NewAgent(cfg, highScore(), emitter, client)
	if err != nil {
		t.Fatalf("NewAgent: %v", err)
	}
	return a
}

func eventTypes(e *mockEmitter) []string {
	var out []string
	for _, ev := range e.getEvents() {
		out = append(out, ev.EventType)
	}
	return out
}

// noInspector hides IsControlPlane so the agent cannot verify the node role.
type noInspector struct{ k8s.Client }

// --- configuration ---

func TestConfig_DefaultsToObserveWithSafeLimits(t *testing.T) {
	cfg := AgentConfig{NodeID: "n"}
	if err := cfg.ValidateConfig(); err != nil {
		t.Fatal(err)
	}
	if cfg.Mode != ModeObserve {
		t.Errorf("default mode = %q, want observe", cfg.Mode)
	}
	if cfg.CooldownSeconds != defaultCooldownSeconds || cfg.MaxActionsPerHour != defaultMaxActionsPerHour || cfg.MaxPodsPerAction != defaultMaxPodsPerAction {
		t.Errorf("unexpected defaults: %+v", cfg)
	}
	for _, ns := range []string{"kube-system", "kube-public", "kube-node-lease"} {
		if !isProtectedNamespace(ns, cfg.ProtectedNamespaces) {
			t.Errorf("%s should be protected by default", ns)
		}
	}
}

func TestConfig_InvalidModeAndNegativeLimitsRejected(t *testing.T) {
	bad := []AgentConfig{
		{NodeID: "n", Mode: "yolo"},
		{NodeID: "n", CooldownSeconds: -1},
		{NodeID: "n", MaxActionsPerHour: -1},
		{NodeID: "n", MaxPodsPerAction: -1},
	}
	for i, cfg := range bad {
		if err := cfg.ValidateConfig(); err == nil {
			t.Errorf("case %d: expected a validation error for %+v", i, cfg)
		}
	}
}

func TestConfig_ExtraProtectedNamespacesAreAdded(t *testing.T) {
	cfg := AgentConfig{NodeID: "n", ProtectedNamespaces: []string{"payments", " ", "kube-system"}}
	if err := cfg.ValidateConfig(); err != nil {
		t.Fatal(err)
	}
	if !isProtectedNamespace("payments", cfg.ProtectedNamespaces) || !isProtectedNamespace("kube-system", cfg.ProtectedNamespaces) {
		t.Errorf("protected namespaces = %v", cfg.ProtectedNamespaces)
	}
	if len(cfg.ProtectedNamespaces) != 4 {
		t.Errorf("expected 4 unique namespaces, got %v", cfg.ProtectedNamespaces)
	}
}

func TestConfig_ModeParsedFromModuleJSON(t *testing.T) {
	var cfg AgentConfig
	if err := json.Unmarshal([]byte(`{"NodeID":"n1","Mode":"enforce","ProtectedNodes":["n9"],"MaxPodsPerAction":2}`), &cfg); err != nil {
		t.Fatal(err)
	}
	if err := cfg.ValidateConfig(); err != nil {
		t.Fatal(err)
	}
	if cfg.Mode != ModeEnforce || cfg.MaxPodsPerAction != 2 || len(cfg.ProtectedNodes) != 1 {
		t.Errorf("unexpected config: %+v", cfg)
	}
}

// --- observe mode (the default) ---

func TestObserveMode_NeverChangesTheCluster(t *testing.T) {
	client := &mockK8sClient{pods: []k8s.PodInfo{rsPod("web-1", "default")}}
	emitter := &mockEmitter{}
	a := agentWith(t, AgentConfig{}, emitter, client) // Mode left empty: must default to observe

	result, err := a.ProcessHeartbeat(context.Background(), newTestHeartbeat(0.8, 0.7))
	if err != nil {
		t.Fatal(err)
	}
	if result == nil || result.Outcome != OutcomeRecommended || result.Mode != ModeObserve {
		t.Fatalf("expected a recommended outcome in observe mode, got %+v", result)
	}
	if len(client.restartedPods)+len(client.deletedPods)+len(client.cordonedNodes) != 0 {
		t.Fatalf("observe mode changed the cluster: %+v", client)
	}
	types := eventTypes(emitter)
	if len(types) != 1 || types[0] != eventRecommended {
		t.Errorf("expected one %s event, got %v", eventRecommended, types)
	}
	var payload map[string]interface{}
	if err := json.Unmarshal(emitter.getEvents()[0].Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload["executed"] != false {
		t.Errorf("payload executed = %v, want false", payload["executed"])
	}
}

// --- enforce mode guardrails ---

func TestEnforce_ProtectedNamespacesAreNeverRestarted(t *testing.T) {
	client := &mockK8sClient{pods: []k8s.PodInfo{rsPod("coredns", "kube-system"), rsPod("pay-1", "payments")}}
	emitter := &mockEmitter{}
	a := agentWith(t, AgentConfig{Mode: ModeEnforce, ProtectedNamespaces: []string{"payments"}}, emitter, client)

	result, err := a.ProcessHeartbeat(context.Background(), newTestHeartbeat(0.8, 0.7))
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != OutcomeSkipped || !strings.Contains(result.Reason, "no eligible pods") {
		t.Fatalf("expected skipped (no eligible pods), got %+v", result)
	}
	if len(client.restartedPods) != 0 {
		t.Fatalf("restarted protected pods: %v", client.restartedPods)
	}
	if types := eventTypes(emitter); len(types) != 1 || types[0] != eventSkipped {
		t.Errorf("expected one %s event and no success event, got %v", eventSkipped, types)
	}
}

func TestEnforce_BarePodsAndDaemonSetPodsAreExcluded(t *testing.T) {
	bare := k8s.PodInfo{Name: "bare", Namespace: "default", NodeName: "node-1", Status: "Running"}
	ds := k8s.PodInfo{Name: "agent", Namespace: "default", NodeName: "node-1", Status: "Running", OwnerKind: "DaemonSet"}
	pending := k8s.PodInfo{Name: "p", Namespace: "default", NodeName: "node-1", Status: "Pending", OwnerKind: "ReplicaSet"}
	other := k8s.PodInfo{Name: "o", Namespace: "default", NodeName: "node-2", Status: "Running", OwnerKind: "ReplicaSet"}
	client := &mockK8sClient{pods: []k8s.PodInfo{bare, ds, pending, other, rsPod("web-1", "default")}}
	a := agentWith(t, AgentConfig{Mode: ModeEnforce}, &mockEmitter{}, client)

	result, err := a.ProcessHeartbeat(context.Background(), newTestHeartbeat(0.8, 0.7))
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != OutcomeExecuted {
		t.Fatalf("expected executed, got %+v", result)
	}
	if len(client.restartedPods) != 1 || client.restartedPods[0] != "default/web-1" {
		t.Fatalf("only the ReplicaSet pod should be restarted, got %v", client.restartedPods)
	}
}

func TestEnforce_RestartsAtMostMaxPodsPerAction(t *testing.T) {
	client := &mockK8sClient{pods: []k8s.PodInfo{rsPod("a", "default"), rsPod("b", "default"), rsPod("c", "default")}}
	a := agentWith(t, AgentConfig{Mode: ModeEnforce, MaxPodsPerAction: 2}, &mockEmitter{}, client)

	result, err := a.ProcessHeartbeat(context.Background(), newTestHeartbeat(0.8, 0.7))
	if err != nil {
		t.Fatal(err)
	}
	if len(client.restartedPods) != 2 || len(result.Targets) != 2 {
		t.Fatalf("expected 2 restarts, got %v targets=%v", client.restartedPods, result.Targets)
	}
}

func TestEnforce_RefusesControlPlaneNode(t *testing.T) {
	client := &mockK8sClient{pods: []k8s.PodInfo{rsPod("web-1", "default")}, controlPlane: map[string]bool{"node-1": true}}
	emitter := &mockEmitter{}
	a := agentWith(t, AgentConfig{Mode: ModeEnforce}, emitter, client)

	result, err := a.ProcessHeartbeat(context.Background(), newTestHeartbeat(0.8, 0.7))
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != OutcomeSkipped || !strings.Contains(result.Reason, "control-plane") {
		t.Fatalf("expected skipped for a control-plane node, got %+v", result)
	}
	if len(client.restartedPods)+len(client.cordonedNodes) != 0 {
		t.Fatal("changed a control-plane node")
	}
}

func TestEnforce_FailsClosedWhenNodeRoleCannotBeVerified(t *testing.T) {
	pods := []k8s.PodInfo{rsPod("web-1", "default")}

	// Client without node inspection.
	inner := &mockK8sClient{pods: pods}
	a := agentWith(t, AgentConfig{Mode: ModeEnforce}, &mockEmitter{}, noInspector{inner})
	result, err := a.ProcessHeartbeat(context.Background(), newTestHeartbeat(0.8, 0.7))
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != OutcomeSkipped || !strings.Contains(result.Reason, "cannot verify") {
		t.Fatalf("expected skipped (cannot verify), got %+v", result)
	}
	if len(inner.restartedPods) != 0 {
		t.Fatal("acted without verifying the node")
	}

	// Inspection error (for example the node does not exist).
	failing := &mockK8sClient{pods: pods, inspectErr: errors.New("node not found")}
	a = agentWith(t, AgentConfig{Mode: ModeEnforce}, &mockEmitter{}, failing)
	result, err = a.ProcessHeartbeat(context.Background(), newTestHeartbeat(0.8, 0.7))
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != OutcomeSkipped || len(failing.restartedPods) != 0 {
		t.Fatalf("expected skipped on inspection error, got %+v", result)
	}
}

func TestEnforce_RefusesProtectedNode(t *testing.T) {
	client := &mockK8sClient{pods: []k8s.PodInfo{rsPod("web-1", "default")}}
	a := agentWith(t, AgentConfig{Mode: ModeEnforce, ProtectedNodes: []string{"node-1"}}, &mockEmitter{}, client)
	result, _ := a.ProcessHeartbeat(context.Background(), newTestHeartbeat(0.8, 0.7))
	if result.Outcome != OutcomeSkipped || !strings.Contains(result.Reason, "protected node") {
		t.Fatalf("expected skipped for a protected node, got %+v", result)
	}
}

func TestEnforce_RefusesHeartbeatForAnotherNode(t *testing.T) {
	client := &mockK8sClient{pods: []k8s.PodInfo{rsPod("web-1", "default")}}
	a := agentWith(t, AgentConfig{Mode: ModeEnforce}, &mockEmitter{}, client)

	hb := newTestHeartbeat(0.8, 0.7)
	hb.NodeID = "node-9"
	result, err := a.ProcessHeartbeat(context.Background(), hb)
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != OutcomeSkipped || !strings.Contains(result.Reason, "monitors") {
		t.Fatalf("expected skipped for a mismatched node, got %+v", result)
	}
	if len(client.restartedPods)+len(client.cordonedNodes) != 0 {
		t.Fatal("acted on a node the agent does not monitor")
	}
}

func TestEnforce_CooldownAndRateLimit(t *testing.T) {
	client := &mockK8sClient{pods: []k8s.PodInfo{rsPod("a", "default")}}
	a := agentWith(t, AgentConfig{Mode: ModeEnforce, CooldownSeconds: 60, MaxActionsPerHour: 2}, &mockEmitter{}, client)
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	a.guard.now = func() time.Time { return now }
	run := func() *ActionResult {
		r, err := a.ProcessHeartbeat(context.Background(), newTestHeartbeat(0.8, 0.7))
		if err != nil {
			t.Fatal(err)
		}
		return r
	}

	if r := run(); r.Outcome != OutcomeExecuted {
		t.Fatalf("first action should execute, got %+v", r)
	}
	if r := run(); r.Outcome != OutcomeSkipped || !strings.Contains(r.Reason, "cooldown") {
		t.Fatalf("second action inside the cooldown should be skipped, got %+v", r)
	}

	now = now.Add(2 * time.Minute)
	if r := run(); r.Outcome != OutcomeExecuted {
		t.Fatalf("action after the cooldown should execute, got %+v", r)
	}

	now = now.Add(2 * time.Minute)
	if r := run(); r.Outcome != OutcomeSkipped || !strings.Contains(r.Reason, "rate limit") {
		t.Fatalf("third action in the hour should hit the rate limit, got %+v", r)
	}

	now = now.Add(2 * time.Hour)
	if r := run(); r.Outcome != OutcomeExecuted {
		t.Fatalf("action after the window should execute, got %+v", r)
	}
	if len(client.restartedPods) != 3 {
		t.Errorf("expected 3 restarts in total, got %d", len(client.restartedPods))
	}
}

func TestEnforce_SkippedActionDoesNotConsumeCooldown(t *testing.T) {
	client := &mockK8sClient{} // no pods: the action is skipped
	a := agentWith(t, AgentConfig{Mode: ModeEnforce}, &mockEmitter{}, client)
	r, _ := a.ProcessHeartbeat(context.Background(), newTestHeartbeat(0.8, 0.7))
	if r.Outcome != OutcomeSkipped {
		t.Fatalf("expected skipped, got %+v", r)
	}
	client.pods = []k8s.PodInfo{rsPod("a", "default")}
	r, _ = a.ProcessHeartbeat(context.Background(), newTestHeartbeat(0.8, 0.7))
	if r.Outcome != OutcomeExecuted {
		t.Fatalf("a skipped action must not start the cooldown, got %+v", r)
	}
}

func TestEnforce_SuccessEventOnlyWhenExecuted(t *testing.T) {
	client := &mockK8sClient{pods: []k8s.PodInfo{rsPod("a", "default")}}
	emitter := &mockEmitter{}
	a := agentWith(t, AgentConfig{Mode: ModeEnforce}, emitter, client)
	if _, err := a.ProcessHeartbeat(context.Background(), newTestHeartbeat(0.8, 0.7)); err != nil {
		t.Fatal(err)
	}
	ev := emitter.getEvents()[0]
	if ev.EventType != eventExecuted || ev.Severity != "high" {
		t.Errorf("unexpected event %s/%s", ev.EventType, ev.Severity)
	}
	var payload map[string]interface{}
	_ = json.Unmarshal(ev.Payload, &payload)
	if payload["executed"] != true || payload["outcome"] != string(OutcomeExecuted) {
		t.Errorf("payload = %v", payload)
	}
	targets, _ := payload["targets"].([]interface{})
	if len(targets) != 1 || targets[0] != "pod/default/a" {
		t.Errorf("targets = %v", payload["targets"])
	}
}

func TestEnforce_FailureIsReportedNotHidden(t *testing.T) {
	client := &mockK8sClient{pods: []k8s.PodInfo{rsPod("a", "default")}}
	emitter := &mockEmitter{}
	a := agentWith(t, AgentConfig{Mode: ModeEnforce}, emitter, client)

	// Make the restart fail after the guardrail checks pass.
	failing := &restartFails{mockK8sClient: client}
	a.k8s = failing

	result, err := a.ProcessHeartbeat(context.Background(), newTestHeartbeat(0.8, 0.7))
	if err == nil || result != nil {
		t.Fatalf("expected an error and no result, got result=%+v err=%v", result, err)
	}
	types := eventTypes(emitter)
	if len(types) != 1 || types[0] != eventFailed {
		t.Errorf("expected one %s event, got %v", eventFailed, types)
	}
	// A failure must not start the cooldown for a successful action.
	if ok, _ := a.guard.allow("node-1"); !ok {
		t.Error("a failed action must not consume the cooldown")
	}
}

type restartFails struct{ *mockK8sClient }

func (r *restartFails) RestartPod(ctx context.Context, ns, name string) error {
	return errors.New("forbidden")
}

func TestEnforce_RescheduleCordonsAndRestartsBoundedPods(t *testing.T) {
	client := &mockK8sClient{pods: []k8s.PodInfo{rsPod("a", "default"), rsPod("b", "default"), rsPod("dns", "kube-system")}}
	a := agentWith(t, AgentConfig{Mode: ModeEnforce, MaxPodsPerAction: 1}, &mockEmitter{}, client)

	// High latency with low CPU selects workload_reschedule.
	hb := HeartbeatSignal{NodeID: "node-1", CPUUsage: 0.4, MemoryUsage: 0.4, DiskIO: 0.3, NetworkIO: 0.2, Latency: 900, Timestamp: time.Now().UTC()}
	result, err := a.ProcessHeartbeat(context.Background(), hb)
	if err != nil {
		t.Fatal(err)
	}
	if result.ActionType != ActionWorkloadReschedule || result.Outcome != OutcomeExecuted {
		t.Fatalf("unexpected result %+v", result)
	}
	if len(client.cordonedNodes) != 1 || len(client.restartedPods) != 1 {
		t.Fatalf("expected 1 cordon and 1 restart, got cordon=%v restart=%v", client.cordonedNodes, client.restartedPods)
	}
	if len(result.Targets) != 2 || result.Targets[0] != "node/node-1" {
		t.Errorf("targets = %v", result.Targets)
	}
}

// --- simulated AI scores ---

func TestSimulatedScoreIsNotUsedToDecide(t *testing.T) {
	// A simulated score of 0.99 must be ignored; the metrics are healthy so the rules find nothing.
	provider := &mockProvider{
		predictFunc: func(ctx context.Context, req ai.PredictRequest) (ai.PredictResponse, error) {
			return ai.PredictResponse{Score: 0.99, Confidence: 0.99, Simulated: true}, nil
		},
	}
	client := &mockK8sClient{pods: []k8s.PodInfo{rsPod("a", "default")}}
	a, err := NewAgent(AgentConfig{NodeID: "node-1", Threshold: 0.75, RuleThresholds: DefaultRuleThresholds(), Mode: ModeEnforce}, provider, &mockEmitter{}, client)
	if err != nil {
		t.Fatal(err)
	}

	healthy := HeartbeatSignal{NodeID: "node-1", CPUUsage: 0.2, MemoryUsage: 0.2, DiskIO: 0.1, NetworkIO: 0.1, Latency: 50, Timestamp: time.Now().UTC()}
	result, err := a.ProcessHeartbeat(context.Background(), healthy)
	if err != nil {
		t.Fatal(err)
	}
	if result != nil || len(client.restartedPods) != 0 {
		t.Fatalf("a simulated score must not trigger action, got %+v", result)
	}

	// When the metrics really are bad, the rule-based path decides and says so.
	stressed := newTestHeartbeat(0.97, 0.9)
	result, err = a.ProcessHeartbeat(context.Background(), stressed)
	if err != nil {
		t.Fatal(err)
	}
	if result == nil || !result.WasRuleBased {
		t.Fatalf("expected a rule-based decision, got %+v", result)
	}
}
