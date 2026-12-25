package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

// These tests render the real chart with helm and check the gateway Deployment against the
// binary: every TITANOPS_* name the chart sets must be read by the code, and the binary
// started with exactly those values must serve /livez and /readyz. They need helm. Without it
// they skip, unless TITANOPS_REQUIRE_HELM=1 (scripts/check-chart-rbac.sh and CI set it).

const chartDir = "../../helm/titanops"

type k8sDoc struct {
	Kind     string `yaml:"kind"`
	Metadata struct {
		Name string `yaml:"name"`
	} `yaml:"metadata"`
	Data map[string]string `yaml:"data"`
	Spec struct {
		Template struct {
			Spec struct {
				Containers []struct {
					Name  string   `yaml:"name"`
					Env   []envVar `yaml:"env"`
					Ports []struct {
						Name          string `yaml:"name"`
						ContainerPort int    `yaml:"containerPort"`
					} `yaml:"ports"`
					LivenessProbe  probe `yaml:"livenessProbe"`
					ReadinessProbe probe `yaml:"readinessProbe"`
				} `yaml:"containers"`
			} `yaml:"spec"`
		} `yaml:"template"`
	} `yaml:"spec"`
}

type probe struct {
	HTTPGet struct {
		Path   string `yaml:"path"`
		Scheme string `yaml:"scheme"`
	} `yaml:"httpGet"`
	TCPSocket map[string]any `yaml:"tcpSocket"`
}

type envVar struct {
	Name      string `yaml:"name"`
	Value     string `yaml:"value"`
	ValueFrom *struct {
		ConfigMapKeyRef *struct{ Name, Key string } `yaml:"configMapKeyRef"`
		SecretKeyRef    *struct{ Name, Key string } `yaml:"secretKeyRef"`
	} `yaml:"valueFrom"`
}

func helmBinary(t *testing.T) string {
	t.Helper()
	bin := os.Getenv("HELM")
	if bin == "" {
		bin = "helm"
	}
	path, err := exec.LookPath(bin)
	if err != nil {
		if os.Getenv("TITANOPS_REQUIRE_HELM") == "1" {
			t.Fatalf("helm is required (TITANOPS_REQUIRE_HELM=1) and was not found: %v", err)
		}
		t.Skip("helm not found; the chart tests need it")
	}
	return path
}

func renderChart(t *testing.T, args ...string) []k8sDoc {
	t.Helper()
	cmd := exec.Command(helmBinary(t), append([]string{"template", "check", chartDir}, args...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("helm template: %v: %s", err, stderr.String())
	}
	dec := yaml.NewDecoder(bytes.NewReader(out))
	var docs []k8sDoc
	for {
		var d k8sDoc
		if err := dec.Decode(&d); err != nil {
			if errors.Is(err, io.EOF) {
				return docs
			}
			t.Fatalf("parsing helm output: %v", err)
		}
		docs = append(docs, d)
	}
}

// gatewayEnv returns the env list of the gateway container and the rendered ConfigMap data.
func gatewayEnv(t *testing.T, docs []k8sDoc) ([]envVar, map[string]string, k8sDoc) {
	t.Helper()
	var cm map[string]string
	var dep k8sDoc
	for _, d := range docs {
		switch {
		case d.Kind == "ConfigMap":
			cm = d.Data
		case d.Kind == "Deployment" && strings.HasSuffix(d.Metadata.Name, "-gateway"):
			dep = d
		}
	}
	if len(dep.Spec.Template.Spec.Containers) != 1 || dep.Spec.Template.Spec.Containers[0].Name != "gateway" {
		t.Fatal("the gateway Deployment has no single container named gateway")
	}
	return dep.Spec.Template.Spec.Containers[0].Env, cm, dep
}

// knownEnvNames returns every TITANOPS_* string literal in the non-test Go files of the
// packages the binary links for configuration: cmd/titanops, gateway and the run mode.
func knownEnvNames(t *testing.T) map[string]bool {
	t.Helper()
	re := regexp.MustCompile(`"(TITANOPS_[A-Z0-9_]+)"`)
	known := map[string]bool{}
	for _, dir := range []string{".", "../../gateway", "../../shared/titanops-config"} {
		files, _ := filepath.Glob(filepath.Join(dir, "*.go"))
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			src, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range re.FindAllSubmatch(src, -1) {
				known[string(m[1])] = true
			}
		}
	}
	if len(known) < 10 {
		t.Fatalf("found only %d TITANOPS_* names in the source; the scan is broken", len(known))
	}
	return known
}

// unreadNames returns the chart names the code never reads, sorted.
func unreadNames(chart []string, known map[string]bool) []string {
	var out []string
	for _, n := range chart {
		if !known[n] {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}

func TestUnreadNamesFindsAnUnknownName(t *testing.T) {
	got := unreadNames([]string{"TITANOPS_HTTP_ADDR", "TITANOPS_EVENT_BUS_URL"}, map[string]bool{"TITANOPS_HTTP_ADDR": true})
	if len(got) != 1 || got[0] != "TITANOPS_EVENT_BUS_URL" {
		t.Fatalf("got %v", got)
	}
}

// allOptions switches on every optional env the gateway Deployment can set.
var allOptions = [][]string{
	{
		"--set", "gateway.auth.existingSecret=tokens",
		"--set", "gateway.cursorKey.existingSecret=cursor",
		"--set", "gateway.tls.existingSecret=tls",
		"--set", "gateway.tls.clientCAKey=ca.crt",
		"--set", "gateway.rateLimit.trustedProxies={10.0.0.0/8}",
		"--set", "global.clusterName=prod-1",
		"--set", "global.otlpEndpoint=http://otel:4318",
	},
	{
		"--set", "gateway.auth.existingSecret=tokens",
		"--set", "gateway.tls.behindTlsProxy=true",
	},
}

func TestChartSetsOnlyNamesTheBinaryReads(t *testing.T) {
	known := knownEnvNames(t)
	seen := map[string]bool{}
	for _, opts := range allOptions {
		env, _, _ := gatewayEnv(t, renderChart(t, opts...))
		var names []string
		for _, e := range env {
			names = append(names, e.Name)
			seen[e.Name] = true
		}
		if bad := unreadNames(names, known); len(bad) > 0 {
			t.Errorf("the chart sets names the binary never reads: %v", bad)
		}
	}
	// The names the F3.4 reconciliation is about must be set by the chart.
	for _, want := range []string{
		"TITANOPS_CLUSTER_NAME", "TITANOPS_GATEWAY_PORT", "TITANOPS_MODEL_DIR", "TITANOPS_OTLP_ENDPOINT",
		"TITANOPS_CORRELATION_TIME_WINDOW", "TITANOPS_CORRELATION_CONFIDENCE_THRESHOLD", "TITANOPS_CORRELATION_INTERVAL",
	} {
		if !seen[want] {
			t.Errorf("the chart does not set %s", want)
		}
	}
	for _, gone := range []string{"TITANOPS_CORRELATION_URL", "TITANOPS_EVENT_BUS_URL"} {
		if seen[gone] {
			t.Errorf("the chart still sets %s", gone)
		}
	}
}

func TestChartHasNoCorrelationOrEventBusWorkload(t *testing.T) {
	for _, opts := range allOptions {
		for _, d := range renderChart(t, opts...) {
			if (d.Kind == "Deployment" || d.Kind == "Service" || d.Kind == "StatefulSet") &&
				(strings.HasSuffix(d.Metadata.Name, "-correlation") || strings.HasSuffix(d.Metadata.Name, "-event-bus")) {
				t.Errorf("%s %s is rendered", d.Kind, d.Metadata.Name)
			}
		}
	}
}

func TestChartProbesAndPorts(t *testing.T) {
	_, _, dep := gatewayEnv(t, renderChart(t))
	c := dep.Spec.Template.Spec.Containers[0]
	if c.LivenessProbe.HTTPGet.Path != "/livez" || c.ReadinessProbe.HTTPGet.Path != "/readyz" {
		t.Errorf("probes: liveness %q, readiness %q", c.LivenessProbe.HTTPGet.Path, c.ReadinessProbe.HTTPGet.Path)
	}
	for _, p := range c.Ports {
		if p.Name == "metrics" {
			t.Error("the gateway declares a metrics port that nothing serves")
		}
	}
	// With mTLS the kubelet cannot present a certificate: the probes check the port.
	_, _, dep = gatewayEnv(t, renderChart(t, allOptions[0]...))
	c = dep.Spec.Template.Spec.Containers[0]
	if c.LivenessProbe.TCPSocket == nil || c.ReadinessProbe.TCPSocket == nil {
		t.Error("with gateway.tls.clientCAKey the probes must be tcpSocket")
	}
}

// chartRuntimeEnv resolves the gateway env of the default chart plus auth and cursor secrets
// the way the kubelet would, with values the test controls for the Secrets.
func chartRuntimeEnv(t *testing.T) (env map[string]string, token string) {
	t.Helper()
	docs := renderChart(t,
		"--set", "gateway.auth.existingSecret=tokens",
		"--set", "gateway.cursorKey.existingSecret=cursor",
		"--set", "global.clusterName=chart-cluster",
	)
	list, cm, _ := gatewayEnv(t, docs)

	token = "chart-env-test-token-0123456789"
	sum := sha256.Sum256([]byte(token))
	entries, _ := json.Marshal([]map[string]string{{"id": "viewer-test", "role": "viewer", "sha256": hex.EncodeToString(sum[:])}})
	tokensFile := filepath.Join(t.TempDir(), "tokens.json")
	if err := os.WriteFile(tokensFile, entries, 0o600); err != nil {
		t.Fatal(err)
	}

	env = map[string]string{}
	for _, e := range list {
		switch {
		case e.ValueFrom != nil && e.ValueFrom.ConfigMapKeyRef != nil:
			v, ok := cm[e.ValueFrom.ConfigMapKeyRef.Key]
			if !ok {
				t.Fatalf("%s reads ConfigMap key %q that the chart does not render", e.Name, e.ValueFrom.ConfigMapKeyRef.Key)
			}
			env[e.Name] = v
		case e.ValueFrom != nil && e.ValueFrom.SecretKeyRef != nil:
			env[e.Name] = strings.Repeat("k", 40) // the Secret the operator creates
		case e.Name == "TITANOPS_GATEWAY_TOKENS_FILE":
			if !strings.HasPrefix(e.Value, "/etc/titanops/gateway-auth/") {
				t.Fatalf("tokens file path %q", e.Value)
			}
			env[e.Name] = tokensFile // the Secret volume, mounted at the same place in a pod
		default:
			env[e.Name] = e.Value
		}
	}
	return env, token
}

func TestLoadConfigFromChartEnv(t *testing.T) {
	env, _ := chartRuntimeEnv(t)
	cfg, err := loadConfig(func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ClusterName != "chart-cluster" {
		t.Errorf("cluster name %q: TITANOPS_CLUSTER_NAME is not read", cfg.ClusterName)
	}
	if cfg.HTTPAddr != ":8080" {
		t.Errorf("listen address %q: TITANOPS_GATEWAY_PORT is not read", cfg.HTTPAddr)
	}
	if cfg.CorrelationTimeWindow != 120*time.Second || cfg.ConfidenceThreshold != 80 || cfg.CorrelationInterval != 5*time.Second {
		t.Errorf("correlation settings: %s, %d, %s", cfg.CorrelationTimeWindow, cfg.ConfidenceThreshold, cfg.CorrelationInterval)
	}
	if cfg.ModelDir != "/opt/titanops/models/" {
		t.Errorf("model dir %q", cfg.ModelDir)
	}
}

func get(t *testing.T, base, path, token string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, base+path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// TestRunWithChartEnvServesProbes starts the real run() with the env of the rendered chart.
func TestRunWithChartEnvServesProbes(t *testing.T) {
	env, token := chartRuntimeEnv(t)
	for k, v := range env {
		t.Setenv(k, v)
	}
	// The pod listens on the chart port. The test listens on a free one.
	t.Setenv("TITANOPS_HTTP_ADDR", "")
	t.Setenv("TITANOPS_MODE", "")

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	base := "http://" + ln.Addr().String()

	atBeforeReady := make(chan struct{})
	releaseReady := make(chan struct{})
	atShutdown := make(chan struct{})
	releaseShutdown := make(chan struct{})
	hooks := runHooks{
		beforeReady:   func() { close(atBeforeReady); <-releaseReady },
		afterNotReady: func() { close(atShutdown); <-releaseShutdown },
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- run(ctx, ln, hooks) }()

	wait := func(c chan struct{}, what string) {
		select {
		case <-c:
		case err := <-done:
			t.Fatalf("run returned while waiting for %s: %v", what, err)
		case <-time.After(60 * time.Second):
			t.Fatalf("timed out waiting for %s", what)
		}
	}

	// Serving, not yet ready: live 200, ready 503 problem+json with the fixed text.
	wait(atBeforeReady, "the server")
	if code, body := get(t, base, "/livez", ""); code != 200 || body != "ok" {
		t.Errorf("/livez before ready: %d %q", code, body)
	}
	code, body := get(t, base, "/readyz", "")
	if code != 503 || !strings.Contains(body, `"not_ready"`) {
		t.Errorf("/readyz before ready: %d %q, want 503 not_ready", code, body)
	}
	close(releaseReady)

	// Ready.
	deadline := time.Now().Add(10 * time.Second)
	for {
		if code, body := get(t, base, "/readyz", ""); code == 200 && body == "ok" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("/readyz never answered 200")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if code, _ := get(t, base, "/livez", ""); code != 200 {
		t.Errorf("/livez: %d", code)
	}
	if code, _ := get(t, base, "/healthz", ""); code != 200 {
		t.Errorf("/healthz (deprecated alias): %d", code)
	}
	// The chart's auth settings are in force: no token 401, the chart's token 200.
	if code, _ := get(t, base, "/v1/modules/health", ""); code != 401 {
		t.Errorf("/v1/modules/health without a token: %d, want 401", code)
	}
	if code, body := get(t, base, "/v1/modules/health", token); code != 200 {
		t.Errorf("/v1/modules/health with the token: %d %s", code, body)
	}
	if code, _ := get(t, base, "/v1/info", token); code != 200 {
		t.Errorf("/v1/info: %d", code)
	} else if _, body := get(t, base, "/v1/info", token); !strings.Contains(body, "chart-cluster") {
		t.Errorf("/v1/info does not carry the cluster name from TITANOPS_CLUSTER_NAME: %s", body)
	}

	// Shutdown begins: ready goes false first, live stays true while things stop.
	cancel()
	wait(atShutdown, "shutdown")
	if code, _ := get(t, base, "/readyz", ""); code != 503 {
		t.Errorf("/readyz after shutdown began: %d, want 503", code)
	}
	if code, _ := get(t, base, "/livez", ""); code != 200 {
		t.Errorf("/livez after shutdown began: %d, want 200", code)
	}
	close(releaseShutdown)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("run: %v", err)
		}
	case <-time.After(60 * time.Second):
		t.Fatal("run did not return after shutdown")
	}
}

func TestRunRefusesInvalidCorrelationSettings(t *testing.T) {
	for name, env := range map[string]map[string]string{
		"window too small":   {"TITANOPS_CORRELATION_TIME_WINDOW": "1s"},
		"window not a time":  {"TITANOPS_CORRELATION_TIME_WINDOW": "soon"},
		"threshold zero":     {"TITANOPS_CORRELATION_CONFIDENCE_THRESHOLD": "0"},
		"threshold text":     {"TITANOPS_CORRELATION_CONFIDENCE_THRESHOLD": "high"},
		"interval too small": {"TITANOPS_CORRELATION_INTERVAL": "10ms"},
		"port zero":          {"TITANOPS_GATEWAY_PORT": "0"},
		"port text":          {"TITANOPS_GATEWAY_PORT": "http"},
	} {
		_, err := loadConfig(func(k string) string { return env[k] })
		if err == nil {
			t.Errorf("%s: want an error, got none", name)
			continue
		}
		for k := range env {
			if !strings.Contains(err.Error(), k) && !strings.Contains(err.Error(), "correlation settings") {
				t.Errorf("%s: error %q does not name the setting", name, err)
			}
		}
	}
}

func TestLoadConfigPrecedence(t *testing.T) {
	get := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	cfg, err := loadConfig(get(map[string]string{"TITANOPS_CLUSTER_ID": "old", "TITANOPS_GATEWAY_PORT": "9000"}))
	if err != nil || cfg.ClusterName != "old" || cfg.HTTPAddr != ":9000" {
		t.Errorf("fallbacks: %+v %v", cfg, err)
	}
	cfg, err = loadConfig(get(map[string]string{
		"TITANOPS_CLUSTER_ID": "old", "TITANOPS_CLUSTER_NAME": "new",
		"TITANOPS_HTTP_ADDR": "127.0.0.1:7000", "TITANOPS_GATEWAY_PORT": "9000",
	}))
	if err != nil || cfg.ClusterName != "new" || cfg.HTTPAddr != "127.0.0.1:7000" {
		t.Errorf("precedence: %+v %v", cfg, err)
	}
	cfg, err = loadConfig(get(nil))
	if err != nil || cfg.ClusterName != "local-dev" || cfg.HTTPAddr != ":8080" {
		t.Errorf("defaults: %+v %v", cfg, err)
	}
}

func TestLoadConfigInvalidDedupWindowIsAnError(t *testing.T) {
	_, err := loadConfig(func(k string) string {
		if k == "TITANOPS_DEDUP_WINDOW" {
			return "soon"
		}
		return ""
	})
	if err == nil || !strings.Contains(err.Error(), "TITANOPS_DEDUP_WINDOW") {
		t.Fatalf("want an error naming the variable, got %v", err)
	}
}
