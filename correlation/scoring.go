package correlation

import (
	"time"

	events "github.com/mercadoalex/titanops/shared/titanops-events"
)

// Scoring constants define the scoring formula parameters.
const (
	// ModuleBaseScore is the score contribution per distinct module (× number of modules).
	ModuleBaseScore = 20
	// AttributeBonus is the bonus per matched attribute type (node, pod, namespace).
	AttributeBonus = 10
	// ProximityBonusClose is the bonus when events are within 10 seconds of each other.
	ProximityBonusClose = 10
	// ProximityBonusNear is the bonus when events are within 30 seconds of each other.
	ProximityBonusNear = 5
	// MaxConfidence is the maximum confidence score.
	MaxConfidence = 100
	// MaxDeploymentRiskBonus is the maximum bonus from OllinAI deployment risk.
	MaxDeploymentRiskBonus = 20
)

// DeploymentRiskBonus normalizes an OllinAI risk score (0-100) to a 0-20 bonus.
// The input is clamped to [0, 100] before dividing by 5.
func DeploymentRiskBonus(riskScore int) int {
	if riskScore < 0 {
		return 0
	}
	if riskScore > 100 {
		return MaxDeploymentRiskBonus
	}
	return riskScore / 5 // 0-100 → 0-20
}

// CalculateConfidence computes the confidence score for a set of correlated events.
//
// Scoring formula:
//   - Base score: number of distinct modules × 20 (2 modules = 40, 3 = 60, 4 = 80)
//   - Attribute bonus: +10 per matching attribute type (node, pod, namespace)
//   - Proximity bonus: +10 if all events within 10s, +5 if within 30s
//   - OllinAI deployment risk bonus: +0-20 when a deployment_risk event is present
//   - Cap at 100
//
// The result is always within 0 to 100.
func CalculateConfidence(evs []events.Event, matchedAttributes []string) int {
	if len(evs) < 2 {
		return 0
	}

	// Count distinct modules.
	modules := make(map[string]bool)
	for _, ev := range evs {
		modules[ev.Source.Module] = true
	}
	numModules := len(modules)

	// Base score: distinct modules × 20.
	score := numModules * ModuleBaseScore

	// Attribute bonus: +10 per matched attribute type.
	score += len(matchedAttributes) * AttributeBonus

	// Proximity bonus based on temporal span of events.
	span := eventTimeSpan(evs)
	if span <= 10*time.Second {
		score += ProximityBonusClose
	} else if span <= 30*time.Second {
		score += ProximityBonusNear
	}

	// OllinAI deployment risk bonus: add normalized risk score (0-20)
	// when an OllinAI deployment_risk event is present in the group.
	score += ollinAIDeploymentRiskBonusFromEvents(evs)

	// Cap at maximum.
	if score > MaxConfidence {
		score = MaxConfidence
	}
	if score < 0 {
		score = 0
	}

	return score
}

// Evidence conventions the correlation engine reads. An emitter that wants the deployment risk
// bonus and the deployment sentence in the narrative adds one evidence item of kind
// EvidenceKindDeployment to its ollinai.deployment_risk event, with these attributes. The
// legacy payload JSON is never parsed here; the legacy converter or the module sets them.
const (
	// DeploymentRiskType is the events.Event type of an OllinAI deployment risk event.
	DeploymentRiskType = "ollinai.deployment_risk"
	// EvidenceKindDeployment is the evidence kind that carries the attributes below.
	EvidenceKindDeployment = "deployment"
	// AttrRiskScore is the integer risk score, 0 to 100.
	AttrRiskScore = "risk_score"
	// AttrService, AttrCommitSHA and AttrDeployer are optional narrative metadata.
	AttrService   = "service"
	AttrCommitSHA = "commit_sha"
	AttrDeployer  = "deployer"
)

// isDeploymentRisk reports whether ev is an OllinAI deployment risk event.
func isDeploymentRisk(ev events.Event) bool {
	return ev.Source.Module == "ollinai" && ev.Type == DeploymentRiskType
}

// deploymentAttrs returns the attributes of the first deployment evidence item, or nil.
func deploymentAttrs(ev events.Event) map[string]string {
	for _, e := range ev.Evidence {
		if e.Kind == EvidenceKindDeployment {
			return e.Attributes
		}
	}
	return nil
}

// ollinAIDeploymentRiskBonusFromEvents checks if an OllinAI deployment_risk event
// is present in the event group and returns the deployment risk bonus.
// If multiple deployment_risk events exist, uses the highest risk score.
func ollinAIDeploymentRiskBonusFromEvents(evs []events.Event) int {
	maxBonus := 0
	for _, ev := range evs {
		if isDeploymentRisk(ev) {
			bonus := DeploymentRiskBonus(extractRiskScore(ev))
			if bonus > maxBonus {
				maxBonus = bonus
			}
		}
	}
	return maxBonus
}

// extractRiskScore reads the risk_score attribute of the deployment evidence item. It returns 0
// if the attribute is missing or is not a plain non-negative integer of at most 3 digits.
func extractRiskScore(ev events.Event) int {
	scoreStr := deploymentAttrs(ev)[AttrRiskScore]
	if scoreStr == "" || len(scoreStr) > 3 {
		return 0
	}
	score := 0
	for _, c := range scoreStr {
		if c < '0' || c > '9' {
			return 0
		}
		score = score*10 + int(c-'0')
	}
	return score
}

// eventTimeSpan returns the duration between the earliest and latest event times.
func eventTimeSpan(evs []events.Event) time.Duration {
	if len(evs) < 2 {
		return 0
	}

	earliest := evs[0].Time
	latest := evs[0].Time

	for _, ev := range evs[1:] {
		if ev.Time.Before(earliest) {
			earliest = ev.Time
		}
		if ev.Time.After(latest) {
			latest = ev.Time
		}
	}

	return latest.Sub(earliest)
}
