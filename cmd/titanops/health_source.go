package main

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/mercadoalex/titanops/gateway"
	platform "github.com/mercadoalex/titanops/shared/titanops-platform"
)

// moduleStatusSource is what the adapter needs from the kernel. *platform.RuntimeKernel
// implements it.
type moduleStatusSource interface {
	ModuleStatuses(ctx context.Context) []platform.ModuleStatus
}

// kernelHealthSource serves module health from the kernel. It holds no copy and invents
// nothing: one record per registered module, read on every call.
type kernelHealthSource struct {
	src moduleStatusSource
	now func() time.Time
}

var _ gateway.ModuleHealthSource = (*kernelHealthSource)(nil)

func newKernelHealthSource(src moduleStatusSource) *kernelHealthSource {
	return &kernelHealthSource{src: src, now: func() time.Time { return time.Now().UTC() }}
}

// ListModuleHealth implements gateway.ModuleHealthSource. A running module reports its own
// HealthCheck. Any other lifecycle state (registered, starting, stopping, stopped, failed)
// is unhealthy, with the state in the message.
func (s *kernelHealthSource) ListModuleHealth(ctx context.Context) ([]gateway.ModuleHealthRecord, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	statuses := s.src.ModuleStatuses(ctx)
	out := make([]gateway.ModuleHealthRecord, 0, len(statuses))
	for _, st := range statuses {
		rec := gateway.ModuleHealthRecord{Module: st.ID, LastCheck: s.now()}
		if st.State != platform.ModuleRunning || st.Health == nil {
			rec.State = gateway.HealthStateUnhealthy
			rec.Message = "module state: " + string(st.State)
			out = append(out, rec)
			continue
		}
		rec.State = healthWord(st.Health.State)
		rec.Message = st.Health.Message
		if !st.Health.LastCheck.IsZero() {
			rec.LastCheck = st.Health.LastCheck.UTC()
		}
		out = append(out, rec)
	}
	return out, nil
}

// healthWord maps a module's health state to the API words. An unknown word is unhealthy,
// never healthy.
func healthWord(s platform.HealthState) string {
	switch s {
	case platform.HealthHealthy:
		return gateway.HealthStateHealthy
	case platform.HealthDegraded:
		return gateway.HealthStateDegraded
	default:
		return gateway.HealthStateUnhealthy
	}
}

// legacyModulesHealthHandler serves GET /api/modules/health, an object keyed by module id,
// from the same source as /v1/modules/health.
func legacyModulesHealthHandler(src gateway.ModuleHealthSource) http.Handler {
	type entry struct {
		State     string    `json:"state"`
		Message   string    `json:"message,omitempty"`
		LastCheck time.Time `json:"last_check"`
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recs, err := src.ListModuleHealth(r.Context())
		if err != nil {
			http.Error(w, "module health is not available", http.StatusServiceUnavailable)
			return
		}
		body := make(map[string]entry, len(recs))
		for _, m := range recs {
			body[m.Module] = entry{State: m.State, Message: m.Message, LastCheck: m.LastCheck}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(body)
	})
}
