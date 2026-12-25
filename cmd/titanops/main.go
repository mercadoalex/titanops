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
	"net/http"
	"os"
	"os/signal"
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
	// ExportConfig holds the telemetry export backend configuration.
	ExportConfig export.Config
}

// DefaultPlatformConfig returns sensible defaults for platform configuration.
func DefaultPlatformConfig() PlatformConfig {
	return PlatformConfig{
		HTTPAddr:              ":8080",
		ModelDir:              "/opt/titanops/models",
		CorrelationTimeWindow: 120 * time.Second,
		ConfidenceThreshold:   80,
		DedupWindow:           5 * time.Second,
		ExportConfig: export.Config{
			Prometheus: &export.PrometheusConfig{
				Enabled: true,
				Port:    9090,
			},
		},
	}
}

// loadConfig loads platform configuration from environment variables with defaults.
func loadConfig() PlatformConfig {
	cfg := DefaultPlatformConfig()

	if addr := os.Getenv("TITANOPS_HTTP_ADDR"); addr != "" {
		cfg.HTTPAddr = addr
	}
	if dir := os.Getenv("TITANOPS_MODEL_DIR"); dir != "" {
		cfg.ModelDir = dir
	}
	if dw := os.Getenv("TITANOPS_DEDUP_WINDOW"); dw != "" {
		if d, err := time.ParseDuration(dw); err == nil {
			cfg.DedupWindow = d
		} else {
			log.Printf("WARN: invalid TITANOPS_DEDUP_WINDOW %q, using default %s", dw, cfg.DedupWindow)
		}
	}

	return cfg
}

func main() {
	log.SetFlags(log.LstdFlags | log.Lshortfile)
	log.Println("TitanOps Platform starting...")

	// 0. Resolve run mode (live, mock, dry-run)
	mode := config.MustCurrentMode()
	log.Printf("Run mode: %s", mode)
	if mode == config.ModeMock {
		log.Printf("Mock seed: %d", config.MockSeed())
	}

	// 1. Load configuration
	cfg := loadConfig()
	log.Printf("Config: addr=%s, models=%s, window=%s, threshold=%d, dedup=%s",
		cfg.HTTPAddr, cfg.ModelDir, cfg.CorrelationTimeWindow, cfg.ConfidenceThreshold, cfg.DedupWindow)

	// 1b. Gateway authentication. Validate before anything starts: the API must never
	// come up open by accident.
	gwAuth, err := gateway.OSAuthenticatorFromEnv()
	if err != nil {
		log.Fatalf("Gateway authentication: %v", err)
	}
	if gwAuth.IsDisabled() {
		if err := gateway.AllowDisabledFor(cfg.HTTPAddr); err != nil {
			log.Fatalf("Gateway authentication: %v", err)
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
		log.Fatalf("Failed to create correlation engine: %v", err)
	}
	log.Printf("Correlation engine initialized (window=%s, threshold=%d)",
		correlationCfg.TimeWindow, correlationCfg.ConfidenceThreshold)

	// 5. Create platform kernel (module lifecycle manager)
	clusterID := os.Getenv("TITANOPS_CLUSTER_ID")
	if clusterID == "" {
		clusterID = "local-dev"
	}
	kernel := platform.NewKernel(clusterID)

	// Wire the kernel event emitter: module events reach the correlation engine (trust
	// internal, through the kernel only) and then the exporter. There is no network ingest.
	kernel.SetEmitter(&enginePipelineEmitter{engine: engine, exporter: exporter})

	// Correlate on a ticker so ingested events can become incidents.
	corrInterval, err := correlationIntervalFromEnv()
	if err != nil {
		log.Fatalf("Correlation interval: %v", err)
	}
	loopCtx, loopCancel := context.WithCancel(context.Background())
	defer loopCancel()
	corrLoop := startCorrelationLoop(loopCtx, engine, corrInterval)
	log.Printf("Correlation loop started (interval=%s)", corrInterval)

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

	// 6. Create API gateway (serves dashboard and exposes platform state)
	gw := gateway.NewGateway()
	limits, err := gateway.LimitsFromEnv(os.Getenv)
	if err != nil {
		log.Fatalf("gateway rate limits: %v", err)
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

	// Health check endpoint for Kubernetes readiness/liveness probes. It is the only
	// unauthenticated route and reveals nothing about the platform.
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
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

	log.Println("Routes registered: /api/health, /api/actions, /api/correlations, /api/overrides (410 Gone unless TITANOPS_GATEWAY_LEGACY_OVERRIDES=enabled), /api/audit, /api/explain/, /healthz, /api/info, /api/modules/health")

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
		log.Fatalf("gateway TLS: %v", err)
	}
	server.TLSConfig = tlsCfg
	if w := gateway.PlainHTTPWarning(cfg.HTTPAddr, tlsCfg != nil, os.Getenv); w != "" {
		log.Printf("WARN: %s", w)
	}

	// Channel to signal shutdown
	shutdown := make(chan os.Signal, 1)
	signal.Notify(shutdown, syscall.SIGINT, syscall.SIGTERM)

	// Start server in background
	go func() {
		var err error
		if tlsCfg != nil {
			log.Printf("HTTPS server listening on %s (min TLS %#x)", cfg.HTTPAddr, tlsCfg.MinVersion)
			err = server.ListenAndServeTLS("", "") // certificates are in TLSConfig
		} else {
			log.Printf("HTTP server listening on %s", cfg.HTTPAddr)
			err = server.ListenAndServe()
		}
		if err != nil && err != http.ErrServerClosed {
			log.Fatalf("HTTP server error: %v", err)
		}
	}()

	// Log integration summary
	log.Println("=== TitanOps Platform Integration ===")
	log.Println("  Kernel → Modules (earthworm, ebeecontrol)")
	log.Println("  Modules → Event Bus → Correlation Engine → Export Adapters")
	log.Println("  Correlation Engine → API Gateway → Dashboard")
	log.Println("  Module lifecycle: Start/Stop/HealthCheck via platform.Module")
	log.Println("======================================")

	// Wait for shutdown signal
	sig := <-shutdown
	log.Printf("Shutdown signal received: %v", sig)

	// Graceful shutdown with timeout
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// Stop modules first (they may need to flush events).
	kernel.StopAll(ctx)

	// Stop the correlation loop and wait for it before exit.
	loopCancel()
	corrLoop.wait()

	if err := server.Shutdown(ctx); err != nil {
		log.Fatalf("Server shutdown failed: %v", err)
	}

	log.Println("TitanOps Platform stopped")

	// Suppress unused variable warnings for components used in integration
	_ = aiProvider
	_ = exporter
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
