// Package main is the TitanOps platform entry point that wires together
// all platform components: the correlation engine, API gateway, export adapters,
// and AI provider. This demonstrates the integration architecture where:
//
//	modules → event bus → correlation engine → export adapters
//	correlation engine → API gateway → dashboard
//
// The cmd package imports everything; nothing imports cmd (one-way dependency direction).
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/mercadoalex/titanops/correlation"
	"github.com/mercadoalex/titanops/gateway"
	"github.com/mercadoalex/titanops/modules/earthworm"
	"github.com/mercadoalex/titanops/modules/ebeecontrol"
	ai "github.com/mercadoalex/titanops/shared/titanops-ai"
	config "github.com/mercadoalex/titanops/shared/titanops-config"
	events "github.com/mercadoalex/titanops/shared/titanops-events"
	export "github.com/mercadoalex/titanops/shared/titanops-export"
	platform "github.com/mercadoalex/titanops/shared/titanops-platform"
)

// PlatformConfig holds the top-level configuration for the TitanOps platform.
type PlatformConfig struct {
	// HTTPAddr is the address for the API gateway to listen on.
	HTTPAddr string
	// ModelDir is the path to ONNX model files for AI inference.
	ModelDir string
	// CorrelationTimeWindow is the correlation engine's sliding window.
	CorrelationTimeWindow time.Duration
	// ConfidenceThreshold is the minimum confidence for auto-action execution.
	ConfidenceThreshold int
	// DedupWindow is the deduplication window for collapsing duplicate events.
	// Default: 5s. Set to 0 to disable.
	DedupWindow time.Duration
	// ClusterName identifies the cluster in /v1/info and in module configuration.
	ClusterName string
	// CorrelationInterval is how often the correlation loop runs Engine.Correlate.
	CorrelationInterval time.Duration
	// OTLPEndpoint is accepted (the chart sets it from global.otlpEndpoint) and logged. No
	// OTLP exporter uses it until F3.5.
	OTLPEndpoint string
	// ExportConfig holds the telemetry export backend configuration.
	ExportConfig export.Config
	// IngestGRPC is the agent channel (F3.8). Off unless TITANOPS_INGEST_GRPC_ENABLED=true.
	IngestGRPC IngestGRPCConfig
}

// DefaultPlatformConfig returns sensible defaults for platform configuration.
func DefaultPlatformConfig() PlatformConfig {
	return PlatformConfig{
		HTTPAddr:              ":8080",
		ModelDir:              "/opt/titanops/models",
		CorrelationTimeWindow: 120 * time.Second,
		ConfidenceThreshold:   80,
		DedupWindow:           5 * time.Second,
		ClusterName:           "local-dev",
		CorrelationInterval:   defaultCorrelationInterval,
		ExportConfig: export.Config{
			Prometheus: &export.PrometheusConfig{
				Enabled: true,
				Port:    9090,
			},
		},
	}
}

// Environment variables the chart sets (helm/titanops/templates/gateway-deployment.yaml).
// docs/configuration.md lists every variable, its default and who reads it.
const (
	envClusterName        = "TITANOPS_CLUSTER_NAME"
	envClusterIDLegacy    = "TITANOPS_CLUSTER_ID" // fallback of envClusterName
	envHTTPAddr           = "TITANOPS_HTTP_ADDR"
	envGatewayPort        = "TITANOPS_GATEWAY_PORT"
	envModelDir           = "TITANOPS_MODEL_DIR"
	envOTLPEndpoint       = "TITANOPS_OTLP_ENDPOINT"
	envCorrelationWindow  = "TITANOPS_CORRELATION_TIME_WINDOW"
	envCorrelationConfThr = "TITANOPS_CORRELATION_CONFIDENCE_THRESHOLD"
	envDedupWindow        = "TITANOPS_DEDUP_WINDOW"
)

// loadConfig loads platform configuration from the environment with defaults. A value that
// is set and invalid is an error: the process never starts on a silent default for a setting
// the operator typed. An empty value means "not set".
func loadConfig(getenv func(string) string) (PlatformConfig, error) {
	cfg := DefaultPlatformConfig()

	// The cluster name: TITANOPS_CLUSTER_NAME (the chart), else TITANOPS_CLUSTER_ID.
	if v := getenv(envClusterName); v != "" {
		cfg.ClusterName = v
	} else if v := getenv(envClusterIDLegacy); v != "" {
		cfg.ClusterName = v
	}

	// The listen address: TITANOPS_HTTP_ADDR wins, else TITANOPS_GATEWAY_PORT as ":<port>".
	if addr := getenv(envHTTPAddr); addr != "" {
		cfg.HTTPAddr = addr
	} else if p := getenv(envGatewayPort); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 {
			return cfg, fmt.Errorf("%s: must be a port between 1 and 65535", envGatewayPort)
		}
		cfg.HTTPAddr = ":" + strconv.Itoa(n)
	}

	if dir := getenv(envModelDir); dir != "" {
		cfg.ModelDir = dir
	}
	cfg.OTLPEndpoint = getenv(envOTLPEndpoint)

	if dw := getenv(envDedupWindow); dw != "" {
		d, err := time.ParseDuration(dw)
		if err != nil {
			return cfg, fmt.Errorf("%s: not a valid duration", envDedupWindow)
		}
		cfg.DedupWindow = d
	}

	if v := getenv(envCorrelationWindow); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return cfg, fmt.Errorf("%s: not a valid duration", envCorrelationWindow)
		}
		cfg.CorrelationTimeWindow = d
	}
	if v := getenv(envCorrelationConfThr); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return cfg, fmt.Errorf("%s: not a valid integer", envCorrelationConfThr)
		}
		cfg.ConfidenceThreshold = n
	}
	if err := correlation.ValidateConfig(correlation.EngineConfig{
		TimeWindow:          cfg.CorrelationTimeWindow,
		ConfidenceThreshold: cfg.ConfidenceThreshold,
	}); err != nil {
		return cfg, fmt.Errorf("correlation settings (%s, %s): %w", envCorrelationWindow, envCorrelationConfThr, err)
	}

	interval, err := parseCorrelationInterval(getenv(envCorrelationInterval))
	if err != nil {
		return cfg, err
	}
	cfg.CorrelationInterval = interval

	ingest, err := loadIngestGRPCConfig(getenv)
	if err != nil {
		return cfg, err
	}
	cfg.IngestGRPC = ingest

	return cfg, nil
}

func main() {
	log.SetFlags(log.LstdFlags | log.Lshortfile)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, nil, runHooks{}); err != nil {
		stop()
		log.Fatalf("TitanOps Platform: %v", err)
	}
}

// runHooks lets a test observe the process between start-up and readiness, and during
// shutdown. Production passes the zero value.
type runHooks struct {
	// beforeReady runs once the HTTP server is serving and before /readyz turns 200.
	beforeReady func()
	// afterNotReady runs when shutdown began and /readyz went back to 503, before anything stops.
	afterNotReady func()
	// ingestListener replaces the agent channel listener (tests). Nil means listen on the
	// configured address.
	ingestListener net.Listener
}

// run is the whole process: it wires the platform, serves HTTP on ln (or on the configured
// address when ln is nil) and returns after ctx is cancelled and everything stopped. It reads
// the process environment because the gateway and the run mode read it too.
func run(ctx context.Context, ln net.Listener, hooks runHooks) error {
	log.Println("TitanOps Platform starting...")

	// 0. Resolve run mode (live, mock, dry-run)
	mode, err := config.CurrentMode()
	if err != nil {
		return fmt.Errorf("run mode: %w", err)
	}
	log.Printf("Run mode: %s", mode)
	if mode == config.ModeMock {
		log.Printf("Mock seed: %d", config.MockSeed())
	}

	// 1. Load configuration
	cfg, err := loadConfig(os.Getenv)
	if err != nil {
		return fmt.Errorf("configuration: %w", err)
	}
	log.Printf("Config: addr=%s, models=%s, window=%s, threshold=%d, dedup=%s, interval=%s, cluster=%s",
		cfg.HTTPAddr, cfg.ModelDir, cfg.CorrelationTimeWindow, cfg.ConfidenceThreshold, cfg.DedupWindow, cfg.CorrelationInterval, cfg.ClusterName)
	if cfg.OTLPEndpoint != "" {
		log.Printf("%s is set. It is accepted and not used yet: no OTLP exporter exists until F3.5.", envOTLPEndpoint)
	}

	// 1b. Gateway authentication. Validate before anything starts: the API must never
	// come up open by accident.
	gwAuth, err := gateway.OSAuthenticatorFromEnv()
	if err != nil {
		return fmt.Errorf("gateway authentication: %w", err)
	}
	if gwAuth.IsDisabled() {
		if err := gateway.AllowDisabledFor(cfg.HTTPAddr); err != nil {
			return fmt.Errorf("gateway authentication: %w", err)
		}
		log.Println("WARNING: gateway authentication is DISABLED. Every request is treated as operator \"anonymous-dev\". Loopback development only.")
	} else {
		log.Printf("Gateway authentication: %d token identities configured", gwAuth.Count())
	}

	// 2. Create AI provider (local ONNX inference, zero cloud dependencies)
	var aiProvider ai.Provider
	switch mode {
	case config.ModeMock:
		// In mock mode, AI provider is nil — predictions not needed for synthetic data
		log.Println("AI provider: skipped (mock mode)")
	default:
		provider, err := ai.NewLocalProvider(cfg.ModelDir)
		if err != nil {
			log.Printf("WARN: AI provider unavailable (models dir: %s): %v", cfg.ModelDir, err)
			log.Println("WARN: AI predictions will not be available until models are configured")
		} else {
			aiProvider = provider
			log.Println("AI provider initialized (local ONNX)")
		}
	}

	// 3. Create export adapters (fan-out telemetry to all configured backends)
	var exporter export.Exporter
	switch mode {
	case config.ModeMock:
		exporter = export.NewMultiExporter(&noOpBackend{name: "mock"})
		log.Println("Export adapters: mock (no-op sink)")
	default:
		exporter = createExporter(cfg.ExportConfig)
		log.Println("Export adapters initialized")
	}

	// 4. Create correlation engine (cross-module event correlation)
	correlationCfg := correlation.EngineConfig{
		TimeWindow:          cfg.CorrelationTimeWindow,
		ConfidenceThreshold: cfg.ConfidenceThreshold,
		DedupWindow:         cfg.DedupWindow,
		AutoActions: []correlation.AutoActionConfig{
			{Type: "isolate_pod", Enabled: true},
			{Type: "alert_operator", Enabled: true},
			{Type: "forensic_report", Enabled: true},
		},
	}

	// Select action executor based on mode
	var actionExecutor correlation.ActionExecutor
	switch mode {
	case config.ModeMock:
		actionExecutor = &correlation.NoOpExecutor{}
		log.Println("Action executor: no-op (mock mode)")
	case config.ModeDryRun:
		actionExecutor = &dryRunExecutor{}
		log.Println("Action executor: dry-run (actions logged, not executed)")
	default:
		// No production executor exists yet. Fail every action explicitly, so an incident
		// records ActionExecuted=false with the reason, instead of a no-op reporting success.
		actionExecutor = &correlation.FailingExecutor{Err: errActionsNotImplemented}
		log.Println("Action executor: none (production executor not yet built; recommended actions are reported as not executed)")
	}

	engine, err := correlation.NewEngine(correlationCfg, exporter, actionExecutor)
	if err != nil {
		return fmt.Errorf("create correlation engine: %w", err)
	}
	log.Printf("Correlation engine initialized (window=%s, threshold=%d)",
		correlationCfg.TimeWindow, correlationCfg.ConfidenceThreshold)

	// 5. Create platform kernel (module lifecycle manager)
	clusterID := cfg.ClusterName
	kernel := platform.NewKernel(clusterID)

	// Wire the kernel event emitter: module events reach the correlation engine (trust
	// internal, through the kernel only) and then the exporter. There is no network ingest.
	kernel.SetEmitter(&enginePipelineEmitter{engine: engine, exporter: exporter})

	// The agent channel (F3.8), if enabled. Its events enter the engine through IngestWire as
	// channel_authenticated and untrusted: one module alone cannot trigger an auto-action.
	// A configuration or TLS error stops the process here, before anything is served.
	var ingest *ingestGRPC
	if cfg.IngestGRPC.Enabled {
		ingest, err = startIngestGRPC(cfg.IngestGRPC, engine, hooks.ingestListener)
		if err != nil {
			return err
		}
		defer func() {
			// Normal shutdown stops it first; this covers an error before that point.
			stopCtx, stopCancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer stopCancel()
			_ = ingest.stop(stopCtx)
		}()
	} else {
		log.Printf("Agent channel: off (%s is not true)", envIngestEnabled)
	}

	// Correlate on a ticker so ingested events can become incidents.
	loopCtx, loopCancel := context.WithCancel(context.Background())
	defer loopCancel()
	corrLoop := startCorrelationLoop(loopCtx, engine, cfg.CorrelationInterval)
	log.Printf("Correlation loop started (interval=%s)", cfg.CorrelationInterval)

	// Wire AI provider if available.
	if aiProvider != nil {
		kernel.SetAIProvider(aiProvider)
	}

	// Register modules.
	if err := kernel.Register(earthworm.New()); err != nil {
		log.Printf("WARN: failed to register earthworm module: %v", err)
	}
	if err := kernel.Register(ebeecontrol.NewModule()); err != nil {
		log.Printf("WARN: failed to register ebeecontrol module: %v", err)
	}

	// Provide module configs (modules will parse their own sections).
	if earthwormCfg := os.Getenv("TITANOPS_EARTHWORM_CONFIG"); earthwormCfg != "" {
		kernel.SetModuleConfig("earthworm", json.RawMessage(earthwormCfg))
	}
	if ebeecontrolCfg := os.Getenv("TITANOPS_EBEECONTROL_CONFIG"); ebeecontrolCfg != "" {
		kernel.SetModuleConfig("ebeecontrol", json.RawMessage(ebeecontrolCfg))
	}

	// Start all modules (fault-isolated — one failing module doesn't crash the platform).
	moduleCtx, moduleCancel := context.WithCancel(context.Background())
	defer moduleCancel()
	if errs := kernel.StartAll(moduleCtx); len(errs) > 0 {
		for _, err := range errs {
			log.Printf("WARN: module start error: %v", err)
		}
	}
	log.Println("Platform kernel initialized with module lifecycle management")
	// Stop running modules on any later start-up error. The normal shutdown calls StopAll
	// too; a second call finds no running module and does nothing.
	defer func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer stopCancel()
		kernel.StopAll(stopCtx)
	}()

	// 6. Create API gateway (serves dashboard and exposes platform state)
	gw := gateway.NewGateway()
	limits, err := gateway.LimitsFromEnv(os.Getenv)
	if err != nil {
		return fmt.Errorf("gateway rate limits: %w", err)
	}
	gwAuth.SetLimits(limits)
	gw.SetAuthenticator(gwAuth)
	if gw.LegacyOverridesEnabled() {
		log.Printf("WARNING: %s=enabled re-enables POST /api/overrides, which has no If-Match guard. Use it for rollback only and unset it as soon as the dashboard build uses /v1.", gateway.EnvLegacyOverrides)
	}
	if err := gw.CursorKeyProblem(); err != nil {
		// Fail closed, not fatal: the other routes keep serving. The message names the
		// rule and never echoes the key.
		log.Printf("ERROR: %s is not usable: %v. GET /v1/incidents, /v1/actions and /v1/audit-entries answer 503 pagination_unavailable until a strong key of at least %d bytes is set.", gateway.EnvCursorKey, err, gateway.MinCursorKeyBytes)
	}
	// GET /v1/info answers 503 not_ready until the gateway has this provider. It reports
	// the same values as the legacy /api/info below.
	gw.SetInfoProvider(func(context.Context) gateway.PlatformInfo {
		return gateway.PlatformInfo{
			Platform: "titanops",
			Version:  "0.1.0",
			Cluster:  clusterID,
			Components: map[string]bool{
				"correlation": true,
				"gateway":     true,
				"ai":          aiProvider != nil,
				"kernel":      true,
			},
		}
	})
	// The incident routes read the correlation engine, not the empty in-memory store.
	gw.SetIncidentStore(newEngineIncidentStore(engine, events.Options{}))
	// Module health comes from the kernel: /v1/modules/health, /api/health and
	// /api/modules/health all read this one source.
	healthSource := newKernelHealthSource(kernel)
	gw.SetModuleHealthSource(healthSource)
	log.Println("API gateway initialized")

	// 7. Register routes on HTTP mux
	mux := http.NewServeMux()
	gw.RegisterRoutes(mux)

	// /healthz is a deprecated alias of GET /livez, kept for one release for probes that
	// still use it (.github/workflows/integration-nightly.yml and older charts). Same fixed
	// body, no authentication, nothing about the platform. GET /livez and GET /readyz are
	// served by the gateway.
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Deprecation", "true")
		w.Header().Set("Link", `</livez>; rel="successor-version"`)
		w.WriteHeader(http.StatusOK)
		fmt.Fprintf(w, "ok")
	})

	// Platform info endpoint (viewer role).
	mux.Handle("/api/info", gw.Protect(gateway.RoleViewer, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		info := map[string]interface{}{
			"platform": "titanops",
			"version":  "0.1.0",
			"cluster":  clusterID,
			"components": map[string]bool{
				"correlation": true,
				"gateway":     true,
				"ai":          aiProvider != nil,
				"kernel":      true,
			},
		}
		_ = json.NewEncoder(w).Encode(info)
	})))

	// Legacy module health endpoint (viewer role), the same source as /v1/modules/health.
	mux.Handle("/api/modules/health", gw.Protect(gateway.RoleViewer, legacyModulesHealthHandler(healthSource)))

	log.Println("Routes registered: /api/health, /api/actions, /api/correlations, /api/overrides (410 Gone unless TITANOPS_GATEWAY_LEGACY_OVERRIDES=enabled), /api/audit, /api/explain/, /livez, /readyz, /healthz (deprecated alias of /livez), /api/info, /api/modules/health")

	// 8. Start HTTP server with graceful shutdown
	server := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}

	tlsCfg, err := gateway.OSTLSConfigFromEnv()
	if err != nil {
		return fmt.Errorf("gateway TLS: %w", err)
	}
	server.TLSConfig = tlsCfg
	if w := gateway.PlainHTTPWarning(cfg.HTTPAddr, tlsCfg != nil, os.Getenv); w != "" {
		log.Printf("WARN: %s", w)
	}

	if ln == nil {
		ln, err = net.Listen("tcp", cfg.HTTPAddr)
		if err != nil {
			return fmt.Errorf("listen on %s: %w", cfg.HTTPAddr, err)
		}
	}

	// Start the server in the background. A serve error ends the process.
	serveErr := make(chan error, 1)
	go func() {
		var err error
		if tlsCfg != nil {
			log.Printf("HTTPS server listening on %s (min TLS %#x)", ln.Addr(), tlsCfg.MinVersion)
			err = server.ServeTLS(ln, "", "") // certificates are in TLSConfig
		} else {
			log.Printf("HTTP server listening on %s", ln.Addr())
			err = server.Serve(ln)
		}
		if err != nil && err != http.ErrServerClosed {
			serveErr <- fmt.Errorf("HTTP server: %w", err)
		}
	}()

	// Log integration summary
	log.Println("=== TitanOps Platform Integration ===")
	log.Println("  Kernel → Modules (earthworm, ebeecontrol)")
	log.Println("  Modules → Event Bus → Correlation Engine → Export Adapters")
	log.Println("  Correlation Engine → API Gateway → Dashboard")
	log.Println("  Module lifecycle: Start/Stop/HealthCheck via platform.Module")
	log.Println("======================================")

	// Ready: configuration loaded, authenticator set, engine created, modules started,
	// incident store and module health wired, correlation loop running, server serving.
	if hooks.beforeReady != nil {
		hooks.beforeReady()
	}
	gw.SetReady(true)
	log.Println("Platform ready (GET /readyz answers 200)")

	var runErr error
	var ingestErr chan error
	if ingest != nil {
		ingestErr = ingest.err
	}
	select {
	case <-ctx.Done():
		log.Printf("Shutdown requested: %v", context.Cause(ctx))
	case runErr = <-serveErr:
	case runErr = <-ingestErr:
	}

	// Not ready first, so the load balancer stops sending traffic while things stop.
	gw.SetReady(false)
	if hooks.afterNotReady != nil {
		hooks.afterNotReady()
	}

	// Graceful shutdown with timeout
	shutCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// Stop taking agent events first, and hand the queued ones to the engine.
	if ingest != nil {
		if err := ingest.stop(shutCtx); err != nil {
			log.Printf("WARN: agent channel shutdown: %v", err)
		}
	}

	// Stop modules (they may need to flush events).
	kernel.StopAll(shutCtx)

	// Stop the correlation loop and wait for it before exit.
	loopCancel()
	corrLoop.wait()

	if err := server.Shutdown(shutCtx); err != nil {
		return fmt.Errorf("server shutdown: %w", err)
	}

	log.Println("TitanOps Platform stopped")
	_ = aiProvider
	_ = exporter
	return runErr
}

// errActionsNotImplemented is reported for every auto-action until a real executor exists.
var errActionsNotImplemented = errors.New("auto-actions are not implemented yet; recommended action was not executed")

// createExporter builds the multi-exporter from the platform configuration.
func createExporter(cfg export.Config) export.Exporter {
	var backends []export.Backend

	if cfg.Prometheus != nil && cfg.Prometheus.Enabled {
		backends = append(backends, &prometheusBackend{port: cfg.Prometheus.Port})
	}
	if cfg.OTLP != nil && cfg.OTLP.Enabled {
		backends = append(backends, &otlpBackend{endpoint: cfg.OTLP.Endpoint})
	}
	if cfg.Splunk != nil && cfg.Splunk.Enabled {
		backends = append(backends, &splunkBackend{hecURL: cfg.Splunk.HECUrl})
	}
	if cfg.Dynatrace != nil && cfg.Dynatrace.Enabled {
		backends = append(backends, &dynatraceBackend{apiURL: cfg.Dynatrace.APIUrl})
	}
	for _, wh := range cfg.Webhooks {
		backends = append(backends, &webhookBackend{endpoint: wh.Endpoint, events: wh.Events})
	}

	return export.NewMultiExporter(backends...)
}

// Backend stubs - these demonstrate the wiring; real implementations
// are in the titanops-export library.

type prometheusBackend struct{ port int }

func (b *prometheusBackend) Name() string                                 { return "prometheus" }
func (b *prometheusBackend) Send(_ context.Context, _ events.Event) error { return nil }
func (b *prometheusBackend) IsEnabled() bool                              { return true }

type otlpBackend struct{ endpoint string }

func (b *otlpBackend) Name() string                                 { return "otlp" }
func (b *otlpBackend) Send(_ context.Context, _ events.Event) error { return nil }
func (b *otlpBackend) IsEnabled() bool                              { return true }

type splunkBackend struct{ hecURL string }

func (b *splunkBackend) Name() string                                 { return "splunk" }
func (b *splunkBackend) Send(_ context.Context, _ events.Event) error { return nil }
func (b *splunkBackend) IsEnabled() bool                              { return true }

type dynatraceBackend struct{ apiURL string }

func (b *dynatraceBackend) Name() string                                 { return "dynatrace" }
func (b *dynatraceBackend) Send(_ context.Context, _ events.Event) error { return nil }
func (b *dynatraceBackend) IsEnabled() bool                              { return true }

type webhookBackend struct {
	endpoint string
	events   []string
}

func (b *webhookBackend) Name() string                                 { return "webhook" }
func (b *webhookBackend) Send(_ context.Context, _ events.Event) error { return nil }
func (b *webhookBackend) IsEnabled() bool                              { return true }

// noOpBackend is a sink that discards all events. Used in mock mode.
type noOpBackend struct{ name string }

func (b *noOpBackend) Name() string                                 { return b.name }
func (b *noOpBackend) Send(_ context.Context, _ events.Event) error { return nil }
func (b *noOpBackend) IsEnabled() bool                              { return true }

// dryRunExecutor logs actions without executing them. Used in dry-run mode.
type dryRunExecutor struct{}

func (d *dryRunExecutor) Execute(_ context.Context, action correlation.AutoAction, incident correlation.CorrelatedIncident) error {
	log.Printf("[DRY-RUN] Would execute action: type=%s params=%v incident=%s confidence=%d",
		action.Type, action.Parameters, incident.IncidentID, incident.ConfidenceScore)
	return nil
}
