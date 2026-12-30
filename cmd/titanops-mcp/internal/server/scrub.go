package server

import (
	"github.com/mercadoalex/titanops/cmd/titanops-mcp/internal/client"
	"github.com/mercadoalex/titanops/cmd/titanops-mcp/internal/sanitize"
)

// scrub sanitizes every string of a decoded response. cut records that something was
// dropped or shortened for count reasons (long arrays, many map keys).
type scrub struct {
	r   *sanitize.Redactor
	cut bool
}

func (s *scrub) id(v string) string    { return s.r.Field(v, sanitize.MaxID) }
func (s *scrub) label(v string) string { return s.r.Field(v, sanitize.MaxLabel) }
func (s *scrub) text(v string) string  { return s.r.Field(v, sanitize.MaxNarrative) }

func (s *scrub) labels(in []string) []string {
	out, dropped := sanitize.Strings(in, sanitize.MaxLabel)
	for i := range out {
		out[i] = s.r.Apply(out[i])
	}
	s.cut = s.cut || dropped
	return out
}

// MaxAlternatives and MaxAlternativeRunes bound the alternatives of a reasoning chain, so
// that a single explanation always fits the output cap.
const (
	MaxAlternatives     = 10
	MaxAlternativeRunes = 256
)

func (s *scrub) alternatives(in []string) []string {
	n := min(len(in), MaxAlternatives)
	out := make([]string, n)
	for i := 0; i < n; i++ {
		out[i] = s.r.Field(in[i], MaxAlternativeRunes)
	}
	s.cut = s.cut || len(in) > n
	return out
}

func (s *scrub) info(in client.PlatformInfo) client.PlatformInfo {
	out := client.PlatformInfo{
		Platform: s.label(in.Platform), Version: s.label(in.Version), Cluster: s.label(in.Cluster),
		Components: map[string]bool{},
	}
	for i, k := range sortedKeys(in.Components) {
		if i >= sanitize.MaxItems {
			s.cut = true
			break
		}
		out.Components[s.label(k)] = in.Components[k]
	}
	return out
}

func (s *scrub) health(in client.ModuleHealth) client.ModuleHealth {
	out := client.ModuleHealth{
		Module: s.id(in.Module), State: s.label(in.State), Message: s.text(in.Message), LastCheck: s.label(in.LastCheck),
	}
	if len(in.Components) > 0 {
		out.Components = map[string]client.ComponentHealth{}
		for i, k := range sortedKeys(in.Components) {
			if i >= sanitize.MaxItems {
				s.cut = true
				break
			}
			c := in.Components[k]
			out.Components[s.label(k)] = client.ComponentHealth{State: s.label(c.State), Message: s.text(c.Message)}
		}
	}
	return out
}

func (s *scrub) incident(in client.Incident) client.Incident {
	return client.Incident{
		ID: s.id(in.ID), Modules: s.ids(in.Modules), Confidence: in.Confidence,
		Narrative: s.text(in.Narrative), MatchedAttributes: s.labels(in.MatchedAttributes),
		DetectedAt: s.label(in.DetectedAt), ActionTaken: in.ActionTaken, ActionOutcome: s.label(in.ActionOutcome),
		EventIDs: s.ids(in.EventIDs),
	}
}

func (s *scrub) ids(in []string) []string {
	out, dropped := sanitize.Strings(in, sanitize.MaxID)
	for i := range out {
		out[i] = s.r.Apply(out[i])
	}
	s.cut = s.cut || dropped
	return out
}

func (s *scrub) reasoning(in client.ReasoningChain) client.ReasoningChain {
	return client.ReasoningChain{
		Observation: s.text(in.Observation), Analysis: s.text(in.Analysis), Action: s.text(in.Action),
		Alternatives: s.alternatives(in.Alternatives),
	}
}

func (s *scrub) action(in client.Action) client.Action {
	return client.Action{
		ID: s.id(in.ID), Module: s.id(in.Module), ActionType: s.label(in.ActionType), Confidence: in.Confidence,
		Reasoning: s.reasoning(in.Reasoning), Outcome: s.label(in.Outcome), Time: s.label(in.Time),
		OverrideBy: s.label(in.OverrideBy), ProposedBy: s.label(in.ProposedBy), ExpiresAt: s.label(in.ExpiresAt),
	}
}

func (s *scrub) explanation(in client.ActionExplanation) client.ActionExplanation {
	return client.ActionExplanation{
		ActionID: s.id(in.ActionID), Module: s.id(in.Module), Confidence: in.Confidence,
		Reasoning: s.reasoning(in.Reasoning), Outcome: s.label(in.Outcome), Timestamp: s.label(in.Timestamp),
	}
}

func (s *scrub) audit(in client.AuditEntry) client.AuditEntry {
	return client.AuditEntry{
		ID: s.id(in.ID), Time: s.label(in.Time), Module: s.id(in.Module), ActionType: s.label(in.ActionType),
		TriggerEvent: s.label(in.TriggerEvent), Confidence: in.Confidence, Reasoning: s.text(in.Reasoning),
		Outcome: s.label(in.Outcome), Identity: s.label(in.Identity), IdentityKind: s.label(in.IdentityKind),
		ScopeUsed: s.label(in.ScopeUsed), RequestID: s.id(in.RequestID), TriggerEventID: s.id(in.TriggerEventID),
		PrevHash: s.label(in.PrevHash), Hash: s.label(in.Hash),
	}
}

func (s *scrub) deployment(in client.DeploymentRiskEntry) client.DeploymentRiskEntry {
	return client.DeploymentRiskEntry{
		Service: s.label(in.Service), CommitSHA: s.label(in.CommitSHA), Deployer: s.label(in.Deployer),
		RiskScore: in.RiskScore, RiskFactors: s.labels(in.RiskFactors), Time: s.label(in.Time),
	}
}
