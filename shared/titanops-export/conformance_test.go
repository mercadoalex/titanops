package export_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	events "github.com/mercadoalex/titanops/shared/titanops-events"
	export "github.com/mercadoalex/titanops/shared/titanops-export"
	"github.com/mercadoalex/titanops/shared/titanops-export/exporttest"
)

const (
	secret = "S3CRET-token-7c1d"
	// 24 bytes of base64, from the Standard Webhooks examples.
	whsec = "whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw"
)

func checkCloudEvent(t *testing.T, body []byte, ev events.Event) {
	t.Helper()
	var ce map[string]any
	if err := json.Unmarshal(body, &ce); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"specversion", "id", "source", "type"} {
		if v, _ := ce[k].(string); v == "" {
			t.Errorf("required CloudEvents attribute %q missing", k)
		}
	}
	if ce["specversion"] != "1.0" || ce["id"] != ev.ID || ce["type"] != export.CloudEventType {
		t.Errorf("unexpected envelope: specversion=%v id=%v type=%v", ce["specversion"], ce["id"], ce["type"])
	}
	data, _ := ce["data"].(map[string]any)
	if data["event_type"] != ev.Type {
		t.Errorf("data does not carry the event: %v", data)
	}
	if len(ev.Evidence) > 0 {
		evid, _ := data["evidence"].([]any)
		first, _ := evid[0].(map[string]any)
		if len(evid) == 0 || first["summary"] != ev.Evidence[0].Summary {
			t.Errorf("data does not carry the legacy payload evidence: %v", data["evidence"])
		}
	}
}

func TestSinkConformance(t *testing.T) {
	specs := []exporttest.Spec{
		{
			Name: "otlp",
			New: func(url, _ string, o ...export.Option) export.Backend {
				return export.NewOTLPBackend(&export.OTLPConfig{Enabled: true, Endpoint: url}, o...)
			},
			WantPath: "/v1/logs",
			CheckBody: func(t *testing.T, body []byte, ev events.Event) {
				var m struct {
					ResourceLogs []struct {
						ScopeLogs []struct {
							LogRecords []struct {
								Body struct {
									StringValue string `json:"stringValue"`
								} `json:"body"`
							} `json:"logRecords"`
						} `json:"scopeLogs"`
					} `json:"resourceLogs"`
				}
				if err := json.Unmarshal(body, &m); err != nil || len(m.ResourceLogs) != 1 ||
					len(m.ResourceLogs[0].ScopeLogs) != 1 || len(m.ResourceLogs[0].ScopeLogs[0].LogRecords) != 1 {
					t.Fatalf("not an OTLP logs request: %v", err)
				}
				if got := m.ResourceLogs[0].ScopeLogs[0].LogRecords[0].Body.StringValue; got != string(export.ToLegacy(ev).Payload) {
					t.Errorf("payload not preserved in the log body")
				}
			},
		},
		{
			Name: "splunk", Secret: secret,
			New: func(url, s string, o ...export.Option) export.Backend {
				return export.NewSplunkBackend(&export.SplunkConfig{Enabled: true, HECUrl: url, HECToken: s}, o...)
			},
			AuthHeader: "Authorization", AuthValue: func(s string) string { return "Splunk " + s },
			WantPath: "/services/collector/event",
		},
		{
			Name: "dynatrace", Secret: secret,
			New: func(url, s string, o ...export.Option) export.Backend {
				return export.NewDynatraceBackend(&export.DynatraceConfig{Enabled: true, APIUrl: url, APIToken: s}, o...)
			},
			AuthHeader: "Authorization", AuthValue: func(s string) string { return "Api-Token " + s },
			WantPath: "/api/v2/events/ingest",
		},
		{
			Name: "datadog", Secret: secret,
			New: func(url, s string, o ...export.Option) export.Backend {
				return export.NewDatadogBackend(&export.DatadogConfig{Enabled: true, APIUrl: url, APIKey: s}, o...)
			},
			AuthHeader: "DD-API-KEY", AuthValue: func(s string) string { return s },
			WantPath: "/api/v1/events",
			CheckBody: func(t *testing.T, body []byte, _ events.Event) {
				var m struct {
					Title string `json:"title"`
					Text  string `json:"text"`
				}
				if err := json.Unmarshal(body, &m); err != nil {
					t.Fatal(err)
				}
				if len(m.Title) > 100 || len(m.Text) > 4000 {
					t.Errorf("title/text exceed Datadog limits: %d/%d", len(m.Title), len(m.Text))
				}
			},
		},
		{
			Name: "webhook-cloudevents",
			New: func(url, _ string, o ...export.Option) export.Backend {
				return export.NewWebhookBackend(export.WebhookConfig{Endpoint: url + "/hook?sig=" + strings.Repeat("q", 8), MaxRetries: exporttest.Retries}, nil, o...)
			},
			WantPath:    "/hook",
			ContentType: "application/cloudevents+json",
			CheckBody:   checkCloudEvent,
		},
		{
			Name: "webhook-cloudevents-signed", Secret: whsec,
			New: func(url, s string, o ...export.Option) export.Backend {
				return export.NewWebhookBackend(export.WebhookConfig{Endpoint: url + "/hook", MaxRetries: exporttest.Retries, SigningSecret: s}, nil, o...)
			},
			WantPath:    "/hook",
			ContentType: "application/cloudevents+json",
			CheckBody:   checkCloudEvent,
			CheckHeaders: func(t *testing.T, h http.Header, body []byte, now time.Time) {
				if err := export.VerifyStandardWebhook(whsec, h, body, now); err != nil {
					t.Errorf("signature does not verify: %v", err)
				}
			},
		},
		{
			Name: "webhook-legacy-json",
			New: func(url, _ string, o ...export.Option) export.Backend {
				return export.NewWebhookBackend(export.WebhookConfig{Endpoint: url + "/hook", MaxRetries: exporttest.Retries, Format: "json"}, nil, o...)
			},
			WantPath: "/hook",
		},
	}
	for _, s := range specs {
		exporttest.RunSinkConformance(t, s)
	}
}
