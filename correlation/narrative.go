package correlation

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	events "github.com/mercadoalex/titanops/shared/titanops-events"
)

// GenerateNarrative produces a human-readable description of a correlated incident.
//
// Template: "Correlated incident detected: {module1} reported {event_type1} and
// {module2} reported {event_type2} on {matched_attrs} within {duration}.
// Confidence: {score}%."
//
// When an OllinAI deployment_risk event is in the group, deployment metadata
// (service name, commit SHA, deployer) is appended if present and non-empty.
func GenerateNarrative(evs []events.Event, matchedAttributes []string, score int) string {
	if len(evs) == 0 {
		return "No events to correlate."
	}

	// Sort events chronologically.
	sorted := make([]events.Event, len(evs))
	copy(sorted, evs)
	sort.SliceStable(sorted, func(i, j int) bool {
		return sorted[i].Time.Before(sorted[j].Time)
	})

	// Collect distinct module contributions.
	type moduleReport struct {
		module    string
		eventType string
	}
	seen := make(map[string]bool)
	var reports []moduleReport
	for _, ev := range sorted {
		if !seen[ev.Source.Module] {
			seen[ev.Source.Module] = true
			reports = append(reports, moduleReport{
				module:    cleanText(ev.Source.Module, 32),
				eventType: cleanText(shortType(ev), 64),
			})
		}
	}

	// Build the module reports string.
	var parts []string
	for _, r := range reports {
		parts = append(parts, fmt.Sprintf("%s reported %s", r.module, r.eventType))
	}

	moduleString := joinWithAnd(parts)

	// Build matched attributes string.
	attrsString := cleanText(strings.Join(matchedAttributes, ", "), 64)

	// Calculate duration.
	duration := eventTimeSpan(sorted)
	durationString := formatDuration(duration)

	narrative := fmt.Sprintf("Correlated incident detected: %s on %s within %s. Confidence: %d%%.",
		moduleString, attrsString, durationString, score)

	// Append OllinAI deployment metadata if present.
	deploymentMeta := generateOllinAIDeploymentMeta(sorted)
	if deploymentMeta != "" {
		narrative += " " + deploymentMeta
	}

	return cleanText(narrative, narrativeBudget)
}

// shortType is the event type without its leading "<module>." segment, for example
// "deployment_risk" for "ollinai.deployment_risk". Narratives read better with the short form.
func shortType(ev events.Event) string {
	return strings.TrimPrefix(ev.Type, ev.Source.Module+".")
}

const (
	// narrativeBudget bounds GenerateNarrative so the engine can append a fixed note and
	// still stay within events.MaxSummaryLen (1024 bytes).
	narrativeBudget = 896
	// unauthenticatedNote is appended by the engine when fewer than MinTrustedModules modules
	// have an authenticated origin. It must stay under 128 bytes.
	unauthenticatedNote = " Not enough authenticated modules: includes unauthenticated claims, no auto-action allowed."
)

// cleanText makes untrusted text safe for a narrative: it drops invalid UTF-8, control and
// format characters (including newlines and bidi controls) and cuts the result to at most max
// bytes on a rune boundary.
func cleanText(s string, max int) string {
	var b strings.Builder
	for _, r := range s {
		if r == utf8.RuneError || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029' {
			continue
		}
		if b.Len()+utf8.RuneLen(r) > max {
			break
		}
		b.WriteRune(r)
	}
	return b.String()
}

// generateOllinAIDeploymentMeta builds a deployment metadata string from OllinAI
// deployment_risk events in the group. Only includes non-empty fields.
// Returns empty string if no OllinAI deployment_risk event is present or all metadata is empty.
func generateOllinAIDeploymentMeta(evs []events.Event) string {
	for _, ev := range evs {
		if isDeploymentRisk(ev) {
			return buildDeploymentMetaString(ev)
		}
	}
	return ""
}

// buildDeploymentMetaString constructs a narrative fragment from the deployment evidence item.
// Includes service name, commit SHA, and deployer only when present and non-empty.
// Also includes risk_score if available.
func buildDeploymentMetaString(ev events.Event) string {
	attrs := deploymentAttrs(ev)
	if attrs == nil {
		return ""
	}

	service := cleanText(attrs[AttrService], 128)
	commitSHA := cleanText(attrs[AttrCommitSHA], 64)
	deployer := cleanText(attrs[AttrDeployer], 128)
	riskScore := ""
	if extractRiskScore(ev) > 0 || attrs[AttrRiskScore] == "0" {
		riskScore = strconv.Itoa(extractRiskScore(ev))
	}

	// If all metadata fields are empty, return nothing.
	if service == "" && commitSHA == "" && deployer == "" {
		return ""
	}

	var sb strings.Builder
	sb.WriteString("Deployment")

	if service != "" {
		sb.WriteString(" of ")
		sb.WriteString(service)
	}

	// Build parenthetical with commit and deployer.
	var metaParts []string
	if commitSHA != "" {
		metaParts = append(metaParts, "commit "+commitSHA)
	}
	if deployer != "" {
		metaParts = append(metaParts, "by "+deployer)
	}
	if len(metaParts) > 0 {
		sb.WriteString(" (")
		sb.WriteString(strings.Join(metaParts, " "))
		sb.WriteString(")")
	}

	if riskScore != "" {
		sb.WriteString(" with risk score ")
		sb.WriteString(riskScore)
	}

	sb.WriteString(" occurred within the correlation window.")
	return sb.String()
}

// joinWithAnd joins strings with ", " and " and " for the last element.
func joinWithAnd(parts []string) string {
	switch len(parts) {
	case 0:
		return ""
	case 1:
		return parts[0]
	case 2:
		return parts[0] + " and " + parts[1]
	default:
		return strings.Join(parts[:len(parts)-1], ", ") + " and " + parts[len(parts)-1]
	}
}

// formatDuration formats a duration into a human-readable string.
func formatDuration(d time.Duration) string {
	if d < time.Second {
		return "less than 1s"
	}
	seconds := int(d.Seconds())
	if seconds < 60 {
		return fmt.Sprintf("%ds", seconds)
	}
	minutes := seconds / 60
	remaining := seconds % 60
	if remaining == 0 {
		return fmt.Sprintf("%dm", minutes)
	}
	return fmt.Sprintf("%dm%ds", minutes, remaining)
}
