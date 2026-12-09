package export

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	events "github.com/mercadoalex/titanops/shared/titanops-events"
)

// DatadogBackend posts events to the Datadog Events API (v1).
type DatadogBackend struct {
	config *DatadogConfig
	snd    *sender
}

// NewDatadogBackend creates a Datadog backend with the given config.
func NewDatadogBackend(config *DatadogConfig, opts ...Option) *DatadogBackend {
	return &DatadogBackend{config: config, snd: newSender(opts...)}
}

func (d *DatadogBackend) Name() string { return "datadog" }

func (d *DatadogBackend) IsEnabled() bool {
	return d.config != nil && d.config.Enabled
}

// Send posts the event to /api/v1/events (used when APIUrl has no path) with the key in the
// DD-API-KEY header. Not yet verified against a live Datadog account.
func (d *DatadogBackend) Send(ctx context.Context, event events.Event) error {
	body, err := FormatDatadog(event)
	if err != nil {
		return &BackendFormatError{BackendName: "datadog", Cause: err}
	}
	headers := map[string]string{"DD-API-KEY": d.config.APIKey}
	return d.snd.post(ctx, withDefaultPath(d.config.APIUrl, "/api/v1/events"), headers, body)
}

type datadogEvent struct {
	Title          string   `json:"title"`
	Text           string   `json:"text"`
	AlertType      string   `json:"alert_type"`
	DateHappened   int64    `json:"date_happened"`
	Host           string   `json:"host,omitempty"`
	AggregationKey string   `json:"aggregation_key,omitempty"`
	SourceTypeName string   `json:"source_type_name"`
	Tags           []string `json:"tags"`
}

const (
	datadogMaxTitle = 100  // Datadog truncates longer titles
	datadogMaxText  = 4000 // and longer bodies
)

// FormatDatadog formats an event as a Datadog Events API v1 body.
func FormatDatadog(e events.Event) ([]byte, error) {
	event := ToLegacy(e)
	host := event.Node
	if host == "" {
		host = event.Pod
	}
	tags := []string{
		"namespace:" + event.Namespace,
		"module:" + event.Module,
		"event_type:" + event.EventType,
		"severity:" + event.Severity,
		"event_id:" + event.EventID,
	}
	keys := make([]string, 0, len(event.Labels))
	for k := range event.Labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		tags = append(tags, k+":"+event.Labels[k])
	}

	ev := datadogEvent{
		Title:          truncate(fmt.Sprintf("TitanOps [%s] %s", event.Module, event.EventType), datadogMaxTitle),
		Text:           truncate(string(event.Payload), datadogMaxText),
		AlertType:      severityToDatadogAlertType(event.Severity),
		DateHappened:   event.Timestamp.Unix(),
		Host:           host,
		AggregationKey: event.Module + ":" + event.EventType,
		SourceTypeName: "titanops",
		Tags:           tags,
	}
	data, err := json.Marshal(ev)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal Datadog JSON: %w", err)
	}
	return data, nil
}

func severityToDatadogAlertType(severity string) string {
	switch strings.ToLower(severity) {
	case "critical", "high":
		return "error"
	case "medium":
		return "warning"
	default:
		return "info"
	}
}

// truncate shortens s to at most n bytes without splitting a UTF-8 sequence.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && n < len(s) && s[n]&0xC0 == 0x80 {
		n--
	}
	return s[:n]
}
