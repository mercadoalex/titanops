package earthworm

import (
	"fmt"
	"strings"
	"sync"
	"time"

	k8s "github.com/mercadoalex/titanops/shared/titanops-k8s"
)

// Mode controls whether the agent may change the cluster.
type Mode string

const (
	// ModeObserve decides and reports, but never changes the cluster. It is the default.
	ModeObserve Mode = "observe"
	// ModeEnforce executes remediation, subject to the guardrails below. It must be
	// selected explicitly in the module configuration.
	ModeEnforce Mode = "enforce"
)

// Outcome describes what happened to a remediation decision.
type Outcome string

const (
	// OutcomeRecommended means observe mode: the action would have been taken, nothing was changed.
	OutcomeRecommended Outcome = "recommended"
	// OutcomeSkipped means a guardrail or an empty target set prevented the action. Nothing was changed.
	OutcomeSkipped Outcome = "skipped"
	// OutcomeExecuted means the cluster was changed. Targets lists what changed.
	OutcomeExecuted Outcome = "executed"
)

// Defaults for the guardrails. Operators may tighten or relax them in the module config.
const (
	defaultCooldownSeconds   = 900 // 15 minutes between actions on the same node
	defaultMaxActionsPerHour = 3   // across all nodes handled by this agent
	defaultMaxPodsPerAction  = 1   // pods restarted by one action
)

// defaultProtectedNamespaces are never touched, regardless of configuration.
var defaultProtectedNamespaces = []string{"kube-system", "kube-public", "kube-node-lease"}

// guard holds the rate-limiting state for enforce mode.
type guard struct {
	mu                sync.Mutex
	now               func() time.Time
	cooldown          time.Duration
	maxActionsPerHour int
	lastByNode        map[string]time.Time
	actionTimes       []time.Time
}

func newGuard(cooldown time.Duration, maxPerHour int) *guard {
	return &guard{
		now:               func() time.Time { return time.Now().UTC() },
		cooldown:          cooldown,
		maxActionsPerHour: maxPerHour,
		lastByNode:        make(map[string]time.Time),
	}
}

// allow reports whether another action on node is permitted now. It does not record anything.
func (g *guard) allow(node string) (bool, string) {
	g.mu.Lock()
	defer g.mu.Unlock()

	now := g.now()
	if last, ok := g.lastByNode[node]; ok && now.Sub(last) < g.cooldown {
		return false, fmt.Sprintf("cooldown: last action on node %s was %s ago (cooldown %s)",
			node, now.Sub(last).Round(time.Second), g.cooldown)
	}

	cutoff := now.Add(-time.Hour)
	recent := 0
	for _, t := range g.actionTimes {
		if t.After(cutoff) {
			recent++
		}
	}
	if recent >= g.maxActionsPerHour {
		return false, fmt.Sprintf("rate limit: %d actions in the last hour (max %d)", recent, g.maxActionsPerHour)
	}
	return true, ""
}

// record notes that an action changed the cluster.
func (g *guard) record(node string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	g.lastByNode[node] = now
	cutoff := now.Add(-time.Hour)
	kept := g.actionTimes[:0]
	for _, t := range g.actionTimes {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	g.actionTimes = append(kept, now)
}

// isProtectedNamespace reports whether namespace must never be touched.
func isProtectedNamespace(namespace string, configured []string) bool {
	for _, ns := range configured {
		if ns == namespace {
			return true
		}
	}
	return false
}

// podEligible reports whether pod may be restarted, and why not if it may not.
// Only running pods that have a controller (so something recreates them) qualify.
// DaemonSet pods and node-owned (static) pods are excluded because deleting them
// does not move the workload.
func podEligible(pod k8s.PodInfo, node string, protectedNamespaces []string) (bool, string) {
	switch {
	case pod.NodeName != node:
		return false, "on another node"
	case isProtectedNamespace(pod.Namespace, protectedNamespaces):
		return false, "protected namespace " + pod.Namespace
	case pod.Status != "Running":
		return false, "not running"
	case pod.OwnerKind == "":
		return false, "no controller (a bare pod would not come back)"
	case pod.OwnerKind == "DaemonSet" || pod.OwnerKind == "Node":
		return false, "owned by " + pod.OwnerKind
	}
	return true, ""
}

// mergeProtectedNamespaces returns the built-in protected namespaces plus any configured extras, without duplicates.
func mergeProtectedNamespaces(extra []string) []string {
	seen := make(map[string]bool)
	var out []string
	for _, ns := range append(append([]string{}, defaultProtectedNamespaces...), extra...) {
		ns = strings.TrimSpace(ns)
		if ns == "" || seen[ns] {
			continue
		}
		seen[ns] = true
		out = append(out, ns)
	}
	return out
}
