package earthworm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"time"

	ai "github.com/mercadoalex/titanops/shared/titanops-ai"
	export "github.com/mercadoalex/titanops/shared/titanops-export"
	k8s "github.com/mercadoalex/titanops/shared/titanops-k8s"
)

const (
	// defaultThreshold is the default anomaly confidence threshold.
	defaultThreshold = 0.75
	// inferenceTimeout is the maximum time allowed for model inference.
	inferenceTimeout = 10 * time.Second
	// moduleID is the AI model module identifier for Earthworm.
	moduleID = "earthworm"
	// eventEmitTimeout is the maximum time allowed for event emission.
	eventEmitTimeout = 5 * time.Second
)

// AgentConfig holds the configuration for the Earthworm agent.
type AgentConfig struct {
	// ModelDir is the path to the directory containing ONNX models.
	ModelDir string
	// Threshold is the anomaly confidence score threshold for triggering
	// remediation actions. Range [0.1, 1.0], default 0.75.
	Threshold float64
	// NodeID is the Kubernetes node this agent monitors.
	NodeID string
	// RuleThresholds contains the static thresholds for rule-based fallback.
	RuleThresholds RuleThresholds

	// Mode is "observe" (default) or "enforce". In observe mode the agent decides
	// and reports but never changes the cluster. Enforce must be chosen explicitly.
	Mode Mode
	// ProtectedNamespaces are added to the built-in list (kube-system, kube-public,
	// kube-node-lease). Pods in these namespaces are never restarted.
	ProtectedNamespaces []string
	// ProtectedNodes are never cordoned or drained of pods (exact node names).
	// Control-plane nodes are also excluded automatically when the Kubernetes
	// client can report node roles; enforce mode refuses to act when it cannot.
	ProtectedNodes []string
	// CooldownSeconds is the minimum time between actions on the same node. Default 900.
	CooldownSeconds int
	// MaxActionsPerHour caps actions across all nodes. Default 3.
	MaxActionsPerHour int
	// MaxPodsPerAction caps how many pods one action may restart. Default 1.
	MaxPodsPerAction int
}

// ValidateConfig validates the agent configuration and applies defaults.
func (c *AgentConfig) ValidateConfig() error {
	if c.Threshold == 0 {
		c.Threshold = defaultThreshold
	}
	if c.Threshold < 0.1 || c.Threshold > 1.0 {
		return fmt.Errorf("threshold must be in range [0.1, 1.0], got %f", c.Threshold)
	}
	if c.NodeID == "" {
		return fmt.Errorf("node ID is required")
	}
	switch c.Mode {
	case "":
		c.Mode = ModeObserve
	case ModeObserve, ModeEnforce:
	default:
		return fmt.Errorf("mode must be %q or %q, got %q", ModeObserve, ModeEnforce, c.Mode)
	}
	if c.CooldownSeconds < 0 || c.MaxActionsPerHour < 0 || c.MaxPodsPerAction < 0 {
		return fmt.Errorf("cooldownSeconds, maxActionsPerHour and maxPodsPerAction must not be negative")
	}
	if c.CooldownSeconds == 0 {
		c.CooldownSeconds = defaultCooldownSeconds
	}
	if c.MaxActionsPerHour == 0 {
		c.MaxActionsPerHour = defaultMaxActionsPerHour
	}
	if c.MaxPodsPerAction == 0 {
		c.MaxPodsPerAction = defaultMaxPodsPerAction
	}
	c.ProtectedNamespaces = mergeProtectedNamespaces(c.ProtectedNamespaces)
	// Apply default rule thresholds if not set.
	if c.RuleThresholds.CPUThreshold == 0 {
		c.RuleThresholds.CPUThreshold = DefaultRuleThresholds().CPUThreshold
	}
	if c.RuleThresholds.MemoryThreshold == 0 {
		c.RuleThresholds.MemoryThreshold = DefaultRuleThresholds().MemoryThreshold
	}
	if c.RuleThresholds.LatencyThreshold == 0 {
		c.RuleThresholds.LatencyThreshold = DefaultRuleThresholds().LatencyThreshold
	}
	return nil
}

// Agent is the Earthworm autonomous node health agent.
// It analyzes heartbeat signals using AI inference and executes
// remediation actions when anomalies are detected above threshold.
type Agent struct {
	config   AgentConfig
	provider ai.Provider
	emitter  EventEmitter
	k8s      k8s.Client
	logger   *log.Logger
	guard    *guard
}

// NewAgent creates a new Earthworm agent with the given configuration and dependencies.
// Returns an error if the configuration is invalid.
func NewAgent(cfg AgentConfig, provider ai.Provider, emitter EventEmitter, k8sClient k8s.Client) (*Agent, error) {
	if err := cfg.ValidateConfig(); err != nil {
		return nil, fmt.Errorf("invalid agent config: %w", err)
	}
	if provider == nil {
		return nil, fmt.Errorf("AI provider is required")
	}
	if emitter == nil {
		return nil, fmt.Errorf("event emitter is required")
	}
	if k8sClient == nil {
		return nil, fmt.Errorf("Kubernetes client is required")
	}

	return &Agent{
		config:   cfg,
		provider: provider,
		emitter:  emitter,
		k8s:      k8sClient,
		logger:   log.New(os.Stderr, "[earthworm] ", log.LstdFlags|log.Lmsgprefix),
		guard: newGuard(
			time.Duration(cfg.CooldownSeconds)*time.Second,
			cfg.MaxActionsPerHour,
		),
	}, nil
}

// ProcessHeartbeat analyzes a heartbeat signal for anomalies and decides what to do.
//
// If the score is below the threshold nothing happens and nil is returned.
//
// If the score reaches the threshold the result is never nil, and result.Outcome
// says what happened:
//   - recommended: observe mode (the default). Nothing was changed.
//   - skipped: a guardrail prevented the action, or there was nothing eligible to act on.
//   - executed: the cluster was changed; result.Targets lists what changed.
//
// If the AI model fails (load error or inference timeout >10s), or the provider
// reports a simulated score, the agent uses rule-based threshold detection.
func (a *Agent) ProcessHeartbeat(ctx context.Context, heartbeat HeartbeatSignal) (*ActionResult, error) {
	score, ruleBased, err := a.getAnomalyScore(ctx, heartbeat)
	if err != nil {
		return nil, fmt.Errorf("anomaly detection failed: %w", err)
	}

	// Score below threshold: log observation, no action.
	if score < a.config.Threshold {
		a.logger.Printf("observation: node=%s score=%.4f threshold=%.4f rule_based=%v — no action",
			heartbeat.NodeID, score, a.config.Threshold, ruleBased)
		return nil, nil
	}

	actionType := selectAction(heartbeat, score)
	result := &ActionResult{
		ActionType:   actionType,
		NodeID:       heartbeat.NodeID,
		Confidence:   score,
		Heartbeat:    heartbeat,
		Timestamp:    time.Now().UTC(),
		WasRuleBased: ruleBased,
		Mode:         a.config.Mode,
	}

	// Observe mode: report what would be done and stop.
	if a.config.Mode != ModeEnforce {
		result.Outcome = OutcomeRecommended
		result.Reason = "observe mode: no cluster changes are made"
		a.logger.Printf("recommended: node=%s type=%s score=%.4f rule_based=%v (observe mode)",
			heartbeat.NodeID, actionType, score, ruleBased)
		a.emitBestEffort(ctx, eventRecommended, "medium", result)
		return result, nil
	}

	// Enforce mode: check the guardrails before touching the cluster.
	if reason := a.checkGuardrails(ctx, heartbeat.NodeID); reason != "" {
		result.Outcome = OutcomeSkipped
		result.Reason = reason
		a.logger.Printf("skipped: node=%s type=%s reason=%s", heartbeat.NodeID, actionType, reason)
		a.emitBestEffort(ctx, eventSkipped, "low", result)
		return result, nil
	}

	targets, skipReason, err := a.executeRemediation(ctx, result)
	if err != nil {
		result.Outcome = OutcomeSkipped
		result.Reason = "remediation failed: " + err.Error()
		a.emitBestEffort(ctx, eventFailed, "high", result)
		return nil, fmt.Errorf("remediation execution failed: %w", err)
	}
	if len(targets) == 0 {
		result.Outcome = OutcomeSkipped
		result.Reason = skipReason
		a.logger.Printf("skipped: node=%s type=%s reason=%s", heartbeat.NodeID, actionType, skipReason)
		a.emitBestEffort(ctx, eventSkipped, "low", result)
		return result, nil
	}

	result.Outcome = OutcomeExecuted
	result.Targets = targets
	a.guard.record(heartbeat.NodeID)
	a.emitBestEffort(ctx, eventExecuted, "high", result)
	a.logger.Printf("action: node=%s type=%s score=%.4f rule_based=%v targets=%v",
		heartbeat.NodeID, actionType, score, ruleBased, targets)

	return result, nil
}

// checkGuardrails returns an empty string when an action on node is allowed, or the reason it is not.
// It fails closed: if the node's role cannot be determined, the action is refused.
func (a *Agent) checkGuardrails(ctx context.Context, node string) string {
	// The heartbeat must come from the node this agent monitors. This stops a spoofed
	// or misrouted signal from steering an action at another node.
	if node != a.config.NodeID {
		return fmt.Sprintf("heartbeat is for node %q but this agent monitors %q", node, a.config.NodeID)
	}
	for _, protected := range a.config.ProtectedNodes {
		if protected == node {
			return fmt.Sprintf("node %s is in the protected node list", node)
		}
	}
	inspector, ok := a.k8s.(k8s.NodeInspector)
	if !ok {
		return "cannot verify the node is not a control-plane node (Kubernetes client has no node inspection)"
	}
	controlPlane, err := inspector.IsControlPlane(ctx, node)
	if err != nil {
		return fmt.Sprintf("cannot verify node %s: %v", node, err)
	}
	if controlPlane {
		return fmt.Sprintf("node %s is a control-plane node", node)
	}
	if ok, reason := a.guard.allow(node); !ok {
		return reason
	}
	return ""
}

// getAnomalyScore attempts AI inference first, falling back to rule-based
// detection on model failure or timeout.
func (a *Agent) getAnomalyScore(ctx context.Context, heartbeat HeartbeatSignal) (float64, bool, error) {
	// Attempt AI inference with timeout.
	inferCtx, cancel := context.WithTimeout(ctx, inferenceTimeout)
	defer cancel()

	features := heartbeat.ToFeatures()
	resp, err := a.provider.Predict(inferCtx, ai.PredictRequest{
		ModuleID: moduleID,
		Features: features,
	})

	if err == nil {
		if resp.Simulated {
			// A placeholder score is not evidence of an anomaly. Use the rules, which
			// look at the actual metrics, and say so in the result.
			a.logger.Printf("note: AI provider returned a simulated score; using rule-based detection")
			return a.fallbackToRules(heartbeat)
		}
		// AI inference succeeded.
		return resp.Score, false, nil
	}

	// AI inference failed — determine if it's a recoverable failure.
	var aiErr *ai.AIError
	if errors.As(err, &aiErr) {
		switch aiErr.Category {
		case ai.ErrModelUnavailable, ai.ErrModelLoadFailed, ai.ErrInferenceTimeout:
			a.logger.Printf("warning: AI model failure (%s), falling back to rule-based detection: %v",
				aiErr.Category, err)
			return a.fallbackToRules(heartbeat)
		case ai.ErrInvalidInput:
			return 0, false, fmt.Errorf("invalid input for AI inference: %w", err)
		}
	}

	// Context deadline exceeded (inference timeout >10s).
	if errors.Is(err, context.DeadlineExceeded) {
		a.logger.Printf("warning: AI inference timeout (>10s), falling back to rule-based detection")
		return a.fallbackToRules(heartbeat)
	}

	// Context cancelled by caller.
	if errors.Is(err, context.Canceled) {
		return 0, false, err
	}

	// Unknown error — fall back to rules.
	a.logger.Printf("warning: unexpected AI error, falling back to rule-based detection: %v", err)
	return a.fallbackToRules(heartbeat)
}

// fallbackToRules uses static threshold detection when AI is unavailable.
func (a *Agent) fallbackToRules(heartbeat HeartbeatSignal) (float64, bool, error) {
	score, rule := a.evaluateRules(heartbeat)
	if rule != "" {
		a.logger.Printf("degraded-mode: rule-based detection triggered rule=%s score=%.4f", rule, score)
	}
	return score, true, nil
}

// executeRemediation performs the Kubernetes action and returns what it changed.
// When nothing was changed and there was no error, skipReason explains why.
func (a *Agent) executeRemediation(ctx context.Context, result *ActionResult) (targets []string, skipReason string, err error) {
	switch result.ActionType {
	case ActionPodRestart:
		return a.restartEligiblePods(ctx, result.NodeID)

	case ActionNodeCordon:
		if err := a.k8s.CordonNode(ctx, result.NodeID); err != nil {
			return nil, "", fmt.Errorf("failed to cordon node %s: %w", result.NodeID, err)
		}
		return []string{"node/" + result.NodeID}, "", nil

	case ActionWorkloadReschedule:
		// Cordon first so restarted pods land elsewhere, then restart a bounded number of pods.
		if err := a.k8s.CordonNode(ctx, result.NodeID); err != nil {
			return nil, "", fmt.Errorf("failed to cordon node for reschedule %s: %w", result.NodeID, err)
		}
		targets = []string{"node/" + result.NodeID}
		restarted, _, err := a.restartEligiblePods(ctx, result.NodeID)
		if err != nil {
			// The node is already cordoned: report that, together with the error.
			return targets, "", err
		}
		return append(targets, restarted...), "", nil

	default:
		return nil, "", fmt.Errorf("unknown action type: %s", result.ActionType)
	}
}

// restartEligiblePods restarts up to MaxPodsPerAction eligible pods on node.
func (a *Agent) restartEligiblePods(ctx context.Context, node string) (targets []string, skipReason string, err error) {
	pods, err := a.k8s.ListPods(ctx, "", map[string]string{})
	if err != nil {
		return nil, "", fmt.Errorf("failed to list pods: %w", err)
	}
	excluded := 0
	for _, pod := range pods {
		if pod.NodeName != node {
			continue
		}
		if ok, _ := podEligible(pod, node, a.config.ProtectedNamespaces); !ok {
			excluded++
			continue
		}
		if len(targets) >= a.config.MaxPodsPerAction {
			break
		}
		if err := a.k8s.RestartPod(ctx, pod.Namespace, pod.Name); err != nil {
			return targets, "", fmt.Errorf("failed to restart pod %s/%s: %w", pod.Namespace, pod.Name, err)
		}
		targets = append(targets, "pod/"+pod.Namespace+"/"+pod.Name)
	}
	if len(targets) == 0 {
		return nil, fmt.Sprintf("no eligible pods on node %s (%d excluded by safety rules)", node, excluded), nil
	}
	return targets, "", nil
}

// Event types emitted by the agent. Only eventExecuted means the cluster changed.
const (
	eventExecuted    = "autonomous_remediation"
	eventRecommended = "remediation_recommended"
	eventSkipped     = "remediation_skipped"
	eventFailed      = "remediation_failed"
)

// emitBestEffort publishes an event and logs, but does not fail, if emission fails.
func (a *Agent) emitBestEffort(ctx context.Context, eventType, severity string, result *ActionResult) {
	if err := a.emitEvent(ctx, eventType, severity, result); err != nil {
		a.logger.Printf("warning: failed to emit %s event: %v", eventType, err)
	}
}

// emitEvent publishes an event describing a remediation decision.
// The event must be emitted within 5 seconds per requirement 10.4.
func (a *Agent) emitEvent(ctx context.Context, eventType, severity string, result *ActionResult) error {
	emitCtx, cancel := context.WithTimeout(ctx, eventEmitTimeout)
	defer cancel()

	payload := map[string]interface{}{
		"node_id":     result.NodeID,
		"confidence":  result.Confidence,
		"action_type": result.ActionType,
		"heartbeat": map[string]interface{}{
			"cpu_usage":    result.Heartbeat.CPUUsage,
			"memory_usage": result.Heartbeat.MemoryUsage,
			"disk_io":      result.Heartbeat.DiskIO,
			"network_io":   result.Heartbeat.NetworkIO,
			"latency":      result.Heartbeat.Latency,
		},
		"rule_based": result.WasRuleBased,
		"mode":       string(result.Mode),
		"outcome":    string(result.Outcome),
		"executed":   result.Outcome == OutcomeExecuted,
		"reason":     result.Reason,
		"targets":    result.Targets,
	}

	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("failed to marshal event payload: %w", err)
	}

	event := export.Event{
		Namespace: "titanops",
		Timestamp: result.Timestamp,
		Severity:  severity,
		Module:    "earthworm",
		EventType: eventType,
		Payload:   payloadBytes,
		Node:      result.NodeID,
		EventID:   fmt.Sprintf("ew-%d", time.Now().UnixNano()),
		Labels: map[string]string{
			"action_type": result.ActionType,
			"confidence":  fmt.Sprintf("%.4f", result.Confidence),
			"rule_based":  fmt.Sprintf("%v", result.WasRuleBased),
			"node_id":     result.NodeID,
			"mode":        string(result.Mode),
			"outcome":     string(result.Outcome),
		},
	}

	return a.emitter.Emit(emitCtx, event)
}
