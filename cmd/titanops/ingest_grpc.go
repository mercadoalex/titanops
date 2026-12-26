package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"net"
	"strconv"
	"time"

	"github.com/mercadoalex/titanops/correlation"
	agentchannel "github.com/mercadoalex/titanops/shared/titanops-agentchannel"
	events "github.com/mercadoalex/titanops/shared/titanops-events"
)

// Environment variables of the agent channel (F3.8). The chart sets them from ingest.grpc.*
// (helm/titanops/templates/ingest-grpc.yaml). docs/configuration.md lists them. The channel
// is off unless TITANOPS_INGEST_GRPC_ENABLED is "true", and then it starts only with a full,
// valid configuration: there is no plain-text mode and no default identity.
const (
	envIngestEnabled           = "TITANOPS_INGEST_GRPC_ENABLED"
	envIngestAddr              = "TITANOPS_INGEST_GRPC_ADDR"
	envIngestCertFile          = "TITANOPS_INGEST_GRPC_CERT_FILE"
	envIngestKeyFile           = "TITANOPS_INGEST_GRPC_KEY_FILE"
	envIngestClientCAFile      = "TITANOPS_INGEST_GRPC_CLIENT_CA_FILE"
	envIngestTrustDomain       = "TITANOPS_INGEST_GRPC_TRUST_DOMAIN"
	envIngestIdentities        = "TITANOPS_INGEST_GRPC_IDENTITIES"
	envIngestReloadInterval    = "TITANOPS_INGEST_GRPC_RELOAD_INTERVAL"
	envIngestMaxStreamsPerID   = "TITANOPS_INGEST_GRPC_MAX_STREAMS_PER_IDENTITY"
	envIngestIdentityRate      = "TITANOPS_INGEST_GRPC_IDENTITY_RATE"
	envIngestIdentityBurst     = "TITANOPS_INGEST_GRPC_IDENTITY_BURST"
	envIngestGlobalRate        = "TITANOPS_INGEST_GRPC_GLOBAL_RATE"
	envIngestGlobalBurst       = "TITANOPS_INGEST_GRPC_GLOBAL_BURST"
	envIngestMaxStreamLifetime = "TITANOPS_INGEST_GRPC_MAX_STREAM_LIFETIME"
	envIngestIdleTimeout       = "TITANOPS_INGEST_GRPC_IDLE_TIMEOUT"
	envIngestQueueSize         = "TITANOPS_INGEST_GRPC_QUEUE_SIZE"
	envIngestReplayMax         = "TITANOPS_INGEST_GRPC_REPLAY_MAX_ENTRIES"
	envIngestReplayMaxPerID    = "TITANOPS_INGEST_GRPC_REPLAY_MAX_PER_IDENTITY"

	defaultIngestAddr = ":9443"
)

// IngestGRPCConfig is the agent channel configuration. The zero value is "off".
type IngestGRPCConfig struct {
	Enabled        bool
	Addr           string
	TLS            agentchannel.TLSFiles
	Policy         agentchannel.IdentityPolicy
	ReloadInterval time.Duration
	Limits         agentchannel.Limits
}

func envBool(name, raw string) (bool, error) {
	switch raw {
	case "", "false":
		return false, nil
	case "true":
		return true, nil
	}
	return false, fmt.Errorf("%s: must be true or false", name)
}

func envInt(name, raw string, min int) (int, error) {
	n, err := strconv.Atoi(raw)
	if err != nil || n < min {
		return 0, fmt.Errorf("%s: must be an integer of at least %d", name, min)
	}
	return n, nil
}

func envFloat(name, raw string) (float64, error) {
	f, err := strconv.ParseFloat(raw, 64)
	if err != nil || !(f > 0) || f > 1e9 {
		return 0, fmt.Errorf("%s: must be a positive number", name)
	}
	return f, nil
}

func envDuration(name, raw string) (time.Duration, error) {
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("%s: must be a positive duration", name)
	}
	return d, nil
}

// loadIngestGRPCConfig reads the agent channel settings. When the channel is enabled, the
// certificate, key, client CA, trust domain and identity mapping are all required and the
// mapping is validated: a missing or invalid value is an error that names the variable, never
// a silent default. When it is not enabled the other variables are not read.
func loadIngestGRPCConfig(getenv func(string) string) (IngestGRPCConfig, error) {
	var c IngestGRPCConfig
	on, err := envBool(envIngestEnabled, getenv(envIngestEnabled))
	if err != nil || !on {
		return c, err
	}
	c.Enabled = true
	c.Addr = defaultIngestAddr
	if v := getenv(envIngestAddr); v != "" {
		if _, _, err := net.SplitHostPort(v); err != nil {
			return c, fmt.Errorf("%s: must be host:port or :port", envIngestAddr)
		}
		c.Addr = v
	}
	c.TLS = agentchannel.TLSFiles{
		CertFile: getenv(envIngestCertFile), KeyFile: getenv(envIngestKeyFile), ClientCAFile: getenv(envIngestClientCAFile),
	}
	for name, v := range map[string]string{
		envIngestCertFile: c.TLS.CertFile, envIngestKeyFile: c.TLS.KeyFile, envIngestClientCAFile: c.TLS.ClientCAFile,
		envIngestTrustDomain: getenv(envIngestTrustDomain), envIngestIdentities: getenv(envIngestIdentities),
	} {
		if v == "" {
			return c, fmt.Errorf("%s: required when %s is true (the channel never runs without mutual TLS and an identity mapping)", name, envIngestEnabled)
		}
	}
	mods, err := agentchannel.ParseIdentityMap(getenv(envIngestIdentities))
	if err != nil {
		return c, fmt.Errorf("%s: %w", envIngestIdentities, err)
	}
	c.Policy = agentchannel.IdentityPolicy{TrustDomain: getenv(envIngestTrustDomain), Modules: mods}
	if err := c.Policy.Validate(nil); err != nil {
		return c, fmt.Errorf("%s, %s: %w", envIngestTrustDomain, envIngestIdentities, err)
	}

	type setter struct {
		name string
		do   func(raw string) error
	}
	for _, s := range []setter{
		{envIngestReloadInterval, func(r string) (err error) { c.ReloadInterval, err = envDuration(envIngestReloadInterval, r); return }},
		{envIngestMaxStreamsPerID, func(r string) (err error) {
			c.Limits.MaxStreamsPerIdentity, err = envInt(envIngestMaxStreamsPerID, r, 1)
			return
		}},
		{envIngestIdentityRate, func(r string) (err error) { c.Limits.IdentityRate, err = envFloat(envIngestIdentityRate, r); return }},
		{envIngestIdentityBurst, func(r string) (err error) { c.Limits.IdentityBurst, err = envFloat(envIngestIdentityBurst, r); return }},
		{envIngestGlobalRate, func(r string) (err error) { c.Limits.GlobalRate, err = envFloat(envIngestGlobalRate, r); return }},
		{envIngestGlobalBurst, func(r string) (err error) { c.Limits.GlobalBurst, err = envFloat(envIngestGlobalBurst, r); return }},
		{envIngestMaxStreamLifetime, func(r string) (err error) {
			c.Limits.MaxStreamLifetime, err = envDuration(envIngestMaxStreamLifetime, r)
			return
		}},
		{envIngestIdleTimeout, func(r string) (err error) { c.Limits.IdleTimeout, err = envDuration(envIngestIdleTimeout, r); return }},
		{envIngestQueueSize, func(r string) (err error) { c.Limits.QueueSize, err = envInt(envIngestQueueSize, r, 1); return }},
		{envIngestReplayMax, func(r string) (err error) { c.Limits.ReplayMaxEntries, err = envInt(envIngestReplayMax, r, 1); return }},
		{envIngestReplayMaxPerID, func(r string) (err error) {
			c.Limits.ReplayMaxPerIdentity, err = envInt(envIngestReplayMaxPerID, r, 1)
			return
		}},
	} {
		if v := getenv(s.name); v != "" {
			if err := s.do(v); err != nil {
				return c, err
			}
		}
	}
	// The per-stream bucket is left at zero: the library makes it follow the identity bucket
	// after the identity defaults, so one stream can use the full identity budget and the
	// identity limit is the one that binds, with or without these variables set.
	return c, nil
}

// ingestGRPC is the running agent channel.
type ingestGRPC struct {
	srv *agentchannel.Server
	ln  net.Listener
	err chan error
}

// startIngestGRPC builds the server and starts serving on ln (or on cfg.Addr if ln is nil).
// engine receives every accepted event through IngestWire: the channel never calls
// Engine.Ingest, which only accepts events the core built itself.
func startIngestGRPC(cfg IngestGRPCConfig, engine *correlation.Engine, ln net.Listener) (*ingestGRPC, error) {
	srv, err := agentchannel.New(agentchannel.Config{
		Policy:         cfg.Policy,
		TLS:            cfg.TLS,
		Limits:         cfg.Limits,
		Events:         events.Options{}, // the same as the engine's: defaults
		ReloadInterval: cfg.ReloadInterval,
		Logger:         slog.Default(),
	}, engine)
	if err != nil {
		return nil, fmt.Errorf("agent channel: %w", err)
	}
	if ln == nil {
		ln, err = net.Listen("tcp", cfg.Addr)
		if err != nil {
			_ = srv.Shutdown(context.Background())
			return nil, fmt.Errorf("agent channel: listen on %s: %w", cfg.Addr, err)
		}
	}
	g := &ingestGRPC{srv: srv, ln: ln, err: make(chan error, 1)}
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, net.ErrClosed) {
			g.err <- fmt.Errorf("agent channel: %w", err)
		}
	}()
	log.Printf("Agent channel (gRPC, mutual TLS 1.3) listening on %s: trust domain %q, %d identities mapped", ln.Addr(), cfg.Policy.TrustDomain, len(cfg.Policy.Modules))
	return g, nil
}

// ingestStopBudget is the most time the channel may take to stop inside the process shutdown
// deadline. A client that keeps a connection open after the GOAWAY would otherwise hold
// Shutdown until the whole deadline, leaving nothing for kernel.StopAll and the HTTP server.
// When the budget ends the connections are closed by force and events still queued are lost
// (the agent was told ACCEPTED, which only means queued: docs/agent-channel.md).
var ingestStopBudget = 10 * time.Second

// stop shuts the channel down: no new streams, queued events handed to the engine. It uses
// at most ingestStopBudget of ctx.
func (g *ingestGRPC) stop(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, ingestStopBudget)
	defer cancel()
	err := g.srv.Shutdown(ctx)
	s := g.srv.Stats()
	log.Printf("Agent channel stopped: %d events accepted, %d delivered, %d engine refusals", s.EventsAccepted, s.DeliveredToEngine, s.SinkErrors)
	return err
}
