package export_test

import (
	"encoding/json"
	"strings"
	"testing"

	export "github.com/mercadoalex/titanops/shared/titanops-export"
	"github.com/mercadoalex/titanops/shared/titanops-export/exporttest"
)

const secret = "S3CRET-token-7c1d"

func TestSinkConformance(t *testing.T) {
	specs := []exporttest.Spec{
		{
			Name: "otlp",
			New: func(url, _ string, o ...export.Option) export.Backend {
				return export.NewOTLPBackend(&export.OTLPConfig{Enabled: true, Endpoint: url}, o...)
			},
			WantPath: "/v1/logs",
			CheckBody: func(t *testing.T, body []byte, ev export.Event) {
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
				if got := m.ResourceLogs[0].ScopeLogs[0].LogRecords[0].Body.StringValue; got != string(ev.Payload) {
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
			CheckBody: func(t *testing.T, body []byte, _ export.Event) {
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
			Name: "webhook",
			New: func(url, _ string, o ...export.Option) export.Backend {
				return export.NewWebhookBackend(export.WebhookConfig{Endpoint: url + "/hook?sig=" + strings.Repeat("q", 8), MaxRetries: exporttest.Retries}, nil, o...)
			},
			WantPath: "/hook",
		},
	}
	for _, s := range specs {
		exporttest.RunSinkConformance(t, s)
	}
}
