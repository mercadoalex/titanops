package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/mercadoalex/titanops/correlation"
	events "github.com/mercadoalex/titanops/shared/titanops-events"
	export "github.com/mercadoalex/titanops/shared/titanops-export"
)

// Correlation loop interval bounds and the env var that sets it.
const (
	envCorrelationInterval     = "TITANOPS_CORRELATION_INTERVAL"
	defaultCorrelationInterval = 5 * time.Second
	minCorrelationInterval     = time.Second
)

// parseCorrelationInterval validates the interval: a Go duration of at least one second.
// An empty value selects the default.
func parseCorrelationInterval(raw string) (time.Duration, error) {
	if raw == "" {
		return defaultCorrelationInterval, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("%s: not a valid duration", envCorrelationInterval)
	}
	if d < minCorrelationInterval {
		return 0, fmt.Errorf("%s: must be at least %s", envCorrelationInterval, minCorrelationInterval)
	}
	return d, nil
}

// correlationIntervalFromEnv reads TITANOPS_CORRELATION_INTERVAL.
func correlationIntervalFromEnv() (time.Duration, error) {
	return parseCorrelationInterval(os.Getenv(envCorrelationInterval))
}

// enginePipelineEmitter is the kernel's EventEmitter. Every event a module emits through the
// kernel reaches the correlation engine as trust internal (the kernel converts it with
// export.FromLegacy), then goes to the exporter best-effort. It is the only path into
// Engine.Ingest; external input never uses it.
type enginePipelineEmitter struct {
	engine   *correlation.Engine
	exporter export.Exporter
}

// Emit ingests the event, then exports it. An Ingest error is returned and the event is not
// exported. Export failures are logged by backend name only and do not fail the emit.
func (p *enginePipelineEmitter) Emit(ctx context.Context, event events.Event) error {
	if err := p.engine.Ingest(ctx, event); err != nil {
		return fmt.Errorf("correlation engine refused an event: %w", err)
	}
	if p.exporter == nil {
		return nil
	}
	for _, r := range p.exporter.Export(ctx, event) {
		if !r.Success {
			log.Printf("WARN: export of a module event failed (backend %q)", r.Backend)
		}
	}
	return nil
}

// correlationLoop runs engine.Correlate every interval until ctx is cancelled.
type correlationLoop struct {
	engine   *correlation.Engine
	interval time.Duration
	done     chan struct{}
}

// startCorrelationLoop starts the loop in a goroutine. Call wait after cancelling ctx.
func startCorrelationLoop(ctx context.Context, engine *correlation.Engine, interval time.Duration) *correlationLoop {
	l := &correlationLoop{engine: engine, interval: interval, done: make(chan struct{})}
	go l.run(ctx)
	return l
}

func (l *correlationLoop) run(ctx context.Context) {
	defer close(l.done)
	t := time.NewTicker(l.interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			incidents, err := l.engine.Correlate(ctx)
			if err != nil {
				if ctx.Err() == nil {
					log.Printf("ERROR: correlation pass failed: %v", err)
				}
				continue
			}
			if len(incidents) > 0 {
				log.Printf("correlation: %d new incident(s)", len(incidents))
			}
		}
	}
}

// wait blocks until the loop goroutine has returned.
func (l *correlationLoop) wait() { <-l.done }
