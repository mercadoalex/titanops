package export

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"sort"
	"strconv"
	"strings"
	"time"

	events "github.com/mercadoalex/titanops/shared/titanops-events"
)

// PrometheusBackend formats events as Prometheus exposition text metrics.
type PrometheusBackend struct {
	config *PrometheusConfig
}

// NewPrometheusBackend creates a new Prometheus backend with the given config.
func NewPrometheusBackend(config *PrometheusConfig) *PrometheusBackend {
	return &PrometheusBackend{config: config}
}

func (p *PrometheusBackend) Name() string { return "prometheus" }

func (p *PrometheusBackend) IsEnabled() bool {
	return p.config != nil && p.config.Enabled
}

// Send formats the event as Prometheus exposition text and logs it.
// Real HTTP serving will be added later.
func (p *PrometheusBackend) Send(_ context.Context, event events.Event) error {
	_, err := FormatPrometheus(event)
	if err != nil {
		return &BackendFormatError{BackendName: "prometheus", Cause: err}
	}
	return nil
}

// FormatPrometheus formats an event as Prometheus exposition text.
func FormatPrometheus(e events.Event) (string, error) {
	event := ToLegacy(e)
	var sb strings.Builder

	// Sanitize metric name components
	module := sanitizeMetricName(event.Module)
	eventType := sanitizeMetricName(event.EventType)
	metricName := fmt.Sprintf("titanops_%s_%s_total", module, eventType)

	// Write HELP and TYPE lines
	sb.WriteString(fmt.Sprintf("# HELP %s TitanOps event counter\n", metricName))
	sb.WriteString(fmt.Sprintf("# TYPE %s counter\n", metricName))

	// Write the metric with labels
	labels := buildPrometheusLabels(event)
	sb.WriteString(fmt.Sprintf("%s{%s} 1 %d\n", metricName, labels, event.Timestamp.UnixMilli()))

	return sb.String(), nil
}

func sanitizeMetricName(s string) string {
	var sb strings.Builder
	for _, c := range s {
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' {
			sb.WriteRune(c)
		} else {
			sb.WriteRune('_')
		}
	}
	return sb.String()
}

func buildPrometheusLabels(event Event) string {
	labels := []string{
		fmt.Sprintf("namespace=%q", event.Namespace),
		fmt.Sprintf("severity=%q", event.Severity),
		fmt.Sprintf("module=%q", event.Module),
		fmt.Sprintf("event_type=%q", event.EventType),
	}
	if event.Node != "" {
		labels = append(labels, fmt.Sprintf("node=%q", event.Node))
	}
	if event.Pod != "" {
		labels = append(labels, fmt.Sprintf("pod=%q", event.Pod))
	}
	if event.EventID != "" {
		labels = append(labels, fmt.Sprintf("event_id=%q", event.EventID))
	}
	return strings.Join(labels, ",")
}

// OTLPBackend serializes events as JSON for OTLP endpoint.
type OTLPBackend struct {
	config *OTLPConfig
	snd    *sender
}

// NewOTLPBackend creates a new OTLP backend with the given config.
func NewOTLPBackend(config *OTLPConfig, opts ...Option) *OTLPBackend {
	return &OTLPBackend{config: config, snd: newSender(opts...)}
}

func (o *OTLPBackend) Name() string { return "otlp" }

func (o *OTLPBackend) IsEnabled() bool {
	return o.config != nil && o.config.Enabled
}

// Send posts the event as an OTLP/HTTP JSON logs request to Endpoint (path /v1/logs is used when
// the endpoint has none).
func (o *OTLPBackend) Send(ctx context.Context, event events.Event) error {
	body, err := FormatOTLPLogsRequest(event)
	if err != nil {
		return &BackendFormatError{BackendName: "otlp", Cause: err}
	}
	return o.snd.post(ctx, withDefaultPath(o.config.Endpoint, "/v1/logs"), nil, body)
}

// otlpLogRecord represents an OTLP log record in JSON format.
type otlpLogRecord struct {
	TimeUnixNano   int64          `json:"timeUnixNano"`
	SeverityNumber int            `json:"severityNumber"`
	SeverityText   string         `json:"severityText"`
	Body           string         `json:"body"`
	Attributes     []otlpKeyValue `json:"attributes"`
	Resource       otlpResource   `json:"resource"`
	TraceID        string         `json:"traceId,omitempty"`
	SpanID         string         `json:"spanId,omitempty"`
}

type otlpKeyValue struct {
	Key   string    `json:"key"`
	Value otlpValue `json:"value"`
}

type otlpValue struct {
	StringValue string `json:"stringValue,omitempty"`
}

type otlpResource struct {
	Attributes []otlpKeyValue `json:"attributes"`
}

// FormatOTLP formats an event as a single flat log record.
//
// Deprecated: this is not a valid OTLP/HTTP request body (it lacks the resourceLogs/scopeLogs
// envelope). OTLPBackend sends FormatOTLPLogsRequest instead.
func FormatOTLP(e events.Event) ([]byte, error) {
	event := ToLegacy(e)
	record := otlpLogRecord{
		TimeUnixNano:   event.Timestamp.UnixNano(),
		SeverityNumber: severityToOTLPNumber(event.Severity),
		SeverityText:   strings.ToUpper(event.Severity),
		Body:           string(event.Payload),
		Attributes: []otlpKeyValue{
			{Key: "event_type", Value: otlpValue{StringValue: event.EventType}},
			{Key: "event_id", Value: otlpValue{StringValue: event.EventID}},
			{Key: "namespace", Value: otlpValue{StringValue: event.Namespace}},
			{Key: "module", Value: otlpValue{StringValue: event.Module}},
		},
		Resource: otlpResource{
			Attributes: []otlpKeyValue{
				{Key: "service.name", Value: otlpValue{StringValue: "titanops-" + event.Module}},
			},
		},
	}

	if event.Node != "" {
		record.Attributes = append(record.Attributes, otlpKeyValue{Key: "k8s.node.name", Value: otlpValue{StringValue: event.Node}})
	}
	if event.Pod != "" {
		record.Attributes = append(record.Attributes, otlpKeyValue{Key: "k8s.pod.name", Value: otlpValue{StringValue: event.Pod}})
	}

	data, err := json.Marshal(record)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal OTLP JSON: %w", err)
	}
	return data, nil
}

func severityToOTLPNumber(severity string) int {
	switch strings.ToLower(severity) {
	case "critical":
		return 21 // FATAL
	case "high":
		return 17 // ERROR
	case "medium":
		return 13 // WARN
	case "low":
		return 9 // INFO
	case "informational":
		return 5 // DEBUG
	default:
		return 0 // UNSPECIFIED
	}
}

// OTLP/HTTP JSON logs request (ExportLogsServiceRequest). 64-bit integers are strings in proto3 JSON.
type otlpAnyValue struct {
	StringValue string `json:"stringValue"`
}

type otlpAttr struct {
	Key   string       `json:"key"`
	Value otlpAnyValue `json:"value"`
}

type otlpLogsRequest struct {
	ResourceLogs []otlpResourceLogs `json:"resourceLogs"`
}

type otlpResourceLogs struct {
	Resource struct {
		Attributes []otlpAttr `json:"attributes"`
	} `json:"resource"`
	ScopeLogs []struct {
		Scope struct {
			Name string `json:"name"`
		} `json:"scope"`
		LogRecords []otlpLogRecordV1 `json:"logRecords"`
	} `json:"scopeLogs"`
}

type otlpLogRecordV1 struct {
	TimeUnixNano         string       `json:"timeUnixNano"`
	ObservedTimeUnixNano string       `json:"observedTimeUnixNano"`
	SeverityNumber       int          `json:"severityNumber"`
	SeverityText         string       `json:"severityText"`
	Body                 otlpAnyValue `json:"body"`
	Attributes           []otlpAttr   `json:"attributes"`
}

// FormatOTLPLogsRequest formats an event as an OTLP/HTTP JSON logs export request.
func FormatOTLPLogsRequest(e events.Event) ([]byte, error) {
	event := ToLegacy(e)
	str := func(k, v string) otlpAttr { return otlpAttr{Key: k, Value: otlpAnyValue{StringValue: v}} }
	ts := fmt.Sprintf("%d", event.Timestamp.UnixNano())
	rec := otlpLogRecordV1{
		TimeUnixNano:         ts,
		ObservedTimeUnixNano: ts,
		SeverityNumber:       severityToOTLPNumber(event.Severity),
		SeverityText:         strings.ToUpper(event.Severity),
		Body:                 otlpAnyValue{StringValue: string(event.Payload)},
		Attributes: []otlpAttr{
			str("event_type", event.EventType),
			str("event_id", event.EventID),
			str("namespace", event.Namespace),
			str("module", event.Module),
		},
	}
	if event.Node != "" {
		rec.Attributes = append(rec.Attributes, str("k8s.node.name", event.Node))
	}
	if event.Pod != "" {
		rec.Attributes = append(rec.Attributes, str("k8s.pod.name", event.Pod))
	}
	keys := make([]string, 0, len(event.Labels))
	for k := range event.Labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		rec.Attributes = append(rec.Attributes, str("label."+k, event.Labels[k]))
	}

	var rl otlpResourceLogs
	rl.Resource.Attributes = []otlpAttr{str("service.name", "titanops-"+event.Module)}
	rl.ScopeLogs = append(rl.ScopeLogs, struct {
		Scope struct {
			Name string `json:"name"`
		} `json:"scope"`
		LogRecords []otlpLogRecordV1 `json:"logRecords"`
	}{LogRecords: []otlpLogRecordV1{rec}})
	rl.ScopeLogs[0].Scope.Name = "titanops-export"

	data, err := json.Marshal(otlpLogsRequest{ResourceLogs: []otlpResourceLogs{rl}})
	if err != nil {
		return nil, fmt.Errorf("failed to marshal OTLP logs request: %w", err)
	}
	return data, nil
}

// SplunkBackend formats events as Splunk HEC JSON payload.
type SplunkBackend struct {
	config *SplunkConfig
	snd    *sender
}

// NewSplunkBackend creates a new Splunk HEC backend with the given config.
func NewSplunkBackend(config *SplunkConfig, opts ...Option) *SplunkBackend {
	return &SplunkBackend{config: config, snd: newSender(opts...)}
}

func (s *SplunkBackend) Name() string { return "splunk" }

func (s *SplunkBackend) IsEnabled() bool {
	return s.config != nil && s.config.Enabled
}

// Send posts the event to the HEC endpoint (/services/collector/event is used when HECUrl has no
// path) with the token in the Authorization header.
func (s *SplunkBackend) Send(ctx context.Context, event events.Event) error {
	body, err := FormatSplunkHEC(event)
	if err != nil {
		return &BackendFormatError{BackendName: "splunk", Cause: err}
	}
	headers := map[string]string{"Authorization": "Splunk " + s.config.HECToken}
	return s.snd.post(ctx, withDefaultPath(s.config.HECUrl, "/services/collector/event"), headers, body)
}

// splunkHECEvent represents a Splunk HTTP Event Collector payload.
type splunkHECEvent struct {
	Time       float64                `json:"time"`
	Host       string                 `json:"host,omitempty"`
	Source     string                 `json:"source"`
	SourceType string                 `json:"sourcetype"`
	Index      string                 `json:"index,omitempty"`
	Event      map[string]interface{} `json:"event"`
}

// FormatSplunkHEC formats an event as Splunk HEC JSON.
func FormatSplunkHEC(e events.Event) ([]byte, error) {
	event := ToLegacy(e)
	host := event.Node
	if host == "" {
		host = event.Pod
	}

	hecEvent := splunkHECEvent{
		Time:       float64(event.Timestamp.UnixMilli()) / 1000.0,
		Host:       host,
		Source:     "titanops:" + event.Module,
		SourceType: "_json",
		Event: map[string]interface{}{
			"event_id":   event.EventID,
			"namespace":  event.Namespace,
			"severity":   event.Severity,
			"module":     event.Module,
			"event_type": event.EventType,
			"payload":    string(event.Payload),
			"node":       event.Node,
			"pod":        event.Pod,
			"labels":     event.Labels,
		},
	}

	data, err := json.Marshal(hecEvent)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal Splunk HEC JSON: %w", err)
	}
	return data, nil
}

// DynatraceBackend formats events as Dynatrace API JSON.
type DynatraceBackend struct {
	config *DynatraceConfig
	snd    *sender
}

// NewDynatraceBackend creates a new Dynatrace backend with the given config.
func NewDynatraceBackend(config *DynatraceConfig, opts ...Option) *DynatraceBackend {
	return &DynatraceBackend{config: config, snd: newSender(opts...)}
}

func (d *DynatraceBackend) Name() string { return "dynatrace" }

func (d *DynatraceBackend) IsEnabled() bool {
	return d.config != nil && d.config.Enabled
}

// Send posts the event to the Events API v2 (/api/v2/events/ingest is used when APIUrl has no path)
// with the token in the Authorization header. Not yet verified against a live tenant.
func (d *DynatraceBackend) Send(ctx context.Context, event events.Event) error {
	body, err := FormatDynatrace(event)
	if err != nil {
		return &BackendFormatError{BackendName: "dynatrace", Cause: err}
	}
	if d.config.EntitySelector != "" {
		var m map[string]any
		if err := json.Unmarshal(body, &m); err != nil {
			return &BackendFormatError{BackendName: "dynatrace", Cause: err}
		}
		m["entitySelector"] = d.config.EntitySelector
		if body, err = json.Marshal(m); err != nil {
			return &BackendFormatError{BackendName: "dynatrace", Cause: err}
		}
	}
	headers := map[string]string{"Authorization": "Api-Token " + d.config.APIToken}
	return d.snd.post(ctx, withDefaultPath(d.config.APIUrl, "/api/v2/events/ingest"), headers, body)
}

// dynatraceEvent represents a Dynatrace ingestion API event.
type dynatraceEvent struct {
	EventType  string            `json:"eventType"`
	Title      string            `json:"title"`
	Timeout    int               `json:"timeout,omitempty"`
	Properties map[string]string `json:"properties"`
	StartTime  int64             `json:"startTime"`
	EndTime    int64             `json:"endTime"`
}

// FormatDynatrace formats an event as Dynatrace API JSON.
func FormatDynatrace(e events.Event) ([]byte, error) {
	event := ToLegacy(e)
	dtEventType := severityToDynatraceEventType(event.Severity)

	properties := map[string]string{
		"event_id":   event.EventID,
		"namespace":  event.Namespace,
		"module":     event.Module,
		"event_type": event.EventType,
		"severity":   event.Severity,
	}
	if event.Node != "" {
		properties["node"] = event.Node
	}
	if event.Pod != "" {
		properties["pod"] = event.Pod
	}
	for k, v := range event.Labels {
		properties["label."+k] = v
	}

	dtEvent := dynatraceEvent{
		EventType:  dtEventType,
		Title:      fmt.Sprintf("TitanOps [%s] %s: %s", event.Module, event.Severity, event.EventType),
		Properties: properties,
		StartTime:  event.Timestamp.UnixMilli(),
		EndTime:    event.Timestamp.UnixMilli(),
	}

	data, err := json.Marshal(dtEvent)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal Dynatrace JSON: %w", err)
	}
	return data, nil
}

func severityToDynatraceEventType(severity string) string {
	switch strings.ToLower(severity) {
	case "critical":
		return "AVAILABILITY_EVENT"
	case "high":
		return "ERROR_EVENT"
	case "medium":
		return "PERFORMANCE_EVENT"
	case "low":
		return "RESOURCE_CONTENTION_EVENT"
	case "informational":
		return "CUSTOM_INFO"
	default:
		return "CUSTOM_INFO"
	}
}

// WebhookBackend formats events as generic JSON with severity filtering.
type WebhookBackend struct {
	config     WebhookConfig
	severities map[string]bool
	timeout    time.Duration
	maxRetries int
	logger     *log.Logger
	snd        *sender
	signKey    []byte // nil when signing is off
	signErr    error  // set when a signing secret was configured but is invalid
	now        func() time.Time
}

// NewWebhookBackend creates a new webhook backend with severity filtering.
func NewWebhookBackend(config WebhookConfig, logger *log.Logger, opts ...Option) *WebhookBackend {
	severities := make(map[string]bool, len(config.Events))
	for _, s := range config.Events {
		severities[strings.ToLower(s)] = true
	}

	timeout := time.Duration(config.TimeoutSec) * time.Second
	if timeout <= 0 || timeout > 10*time.Second {
		timeout = 10 * time.Second
	}

	maxRetries := config.MaxRetries
	if maxRetries <= 0 {
		maxRetries = 3
	}

	// Config supplies the defaults for timeout and retries; explicit caller options override them.
	opts = append([]Option{WithTimeout(timeout), WithRetry(maxRetries, 0)}, opts...)

	var signKey []byte
	var signErr error
	if config.SigningSecret != "" {
		signKey, signErr = parseSigningSecret(config.SigningSecret)
	}

	return &WebhookBackend{
		signKey:    signKey,
		signErr:    signErr,
		now:        time.Now,
		config:     config,
		severities: severities,
		timeout:    timeout,
		maxRetries: maxRetries,
		logger:     logger,
		snd:        newSender(opts...),
	}
}

// Name identifies the destination without userinfo, query string or fragment.
func (w *WebhookBackend) Name() string {
	return "webhook:" + redactRawURL(w.config.Endpoint)
}

func (w *WebhookBackend) IsEnabled() bool {
	return w.config.Endpoint != ""
}

// Send formats the event as JSON and dispatches it if it passes the severity filter.
func (w *WebhookBackend) Send(ctx context.Context, event events.Event) error {
	// Filter by severity before dispatch
	if !w.matchesSeverity(string(event.Severity)) {
		return nil // Event filtered out, not an error
	}

	if w.signErr != nil {
		return w.signErr // fail closed: never send unsigned when signing was requested
	}

	var body []byte
	var err error
	contentType := events.CloudEventsContentType
	msgID := event.ID // the id the receiver sees in the body, used for the signature
	switch strings.ToLower(w.config.Format) {
	case "", "cloudevents":
		body, err = FormatCloudEvent(event)
	case "json":
		body, err = FormatWebhook(event)
		contentType = "application/json"
		msgID = ToLegacy(event).EventID
	default:
		return &BackendFormatError{BackendName: w.Name(), Cause: fmt.Errorf("unknown format %q", w.config.Format)}
	}
	if err != nil {
		return &BackendFormatError{BackendName: w.Name(), Cause: err}
	}

	headers := func() map[string]string {
		h := map[string]string{"Content-Type": contentType}
		if w.signKey != nil {
			ts := w.now().Unix()
			h[headerWebhookID] = msgID
			h[headerWebhookTimestamp] = strconv.FormatInt(ts, 10)
			h[headerWebhookSignature] = signStandardWebhook(w.signKey, msgID, ts, body)
		}
		return h
	}
	if w.signKey != nil && msgID == "" {
		return &BackendFormatError{BackendName: w.Name(), Cause: ErrMissingEventID}
	}
	return w.snd.postWith(ctx, w.config.Endpoint, headers, body)
}

// matchesSeverity checks if the event severity matches the configured severity filter.
// If no severities are configured, all events pass.
func (w *WebhookBackend) matchesSeverity(severity string) bool {
	if len(w.severities) == 0 {
		return true
	}
	return w.severities[strings.ToLower(severity)]
}

// Timeout returns the configured timeout for webhook requests.
func (w *WebhookBackend) Timeout() time.Duration {
	return w.timeout
}

// MaxRetries returns the configured max retry count.
func (w *WebhookBackend) MaxRetries() int {
	return w.maxRetries
}

// webhookPayload represents the generic JSON webhook payload.
type webhookPayload struct {
	EventID   string            `json:"event_id"`
	Timestamp string            `json:"timestamp"`
	Namespace string            `json:"namespace"`
	Severity  string            `json:"severity"`
	Module    string            `json:"module"`
	EventType string            `json:"event_type"`
	Node      string            `json:"node,omitempty"`
	Pod       string            `json:"pod,omitempty"`
	Payload   string            `json:"payload"`
	Labels    map[string]string `json:"labels,omitempty"`
}

// FormatWebhook formats an event as generic JSON for webhook dispatch.
func FormatWebhook(e events.Event) ([]byte, error) {
	event := ToLegacy(e)
	payload := webhookPayload{
		EventID:   event.EventID,
		Timestamp: event.Timestamp.UTC().Format(time.RFC3339Nano),
		Namespace: event.Namespace,
		Severity:  event.Severity,
		Module:    event.Module,
		EventType: event.EventType,
		Node:      event.Node,
		Pod:       event.Pod,
		Payload:   string(event.Payload),
		Labels:    event.Labels,
	}

	data, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal webhook JSON: %w", err)
	}
	return data, nil
}

// BackendFormatError represents a failure to format an event for a backend.
type BackendFormatError struct {
	BackendName string
	Cause       error
}

func (e *BackendFormatError) Error() string {
	return fmt.Sprintf("backend %q format failed: %v", e.BackendName, e.Cause)
}

func (e *BackendFormatError) Unwrap() error {
	return e.Cause
}
