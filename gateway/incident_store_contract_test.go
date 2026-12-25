package gateway_test

import (
	"context"
	"testing"
	"time"

	"github.com/mercadoalex/titanops/gateway"
	"github.com/mercadoalex/titanops/gateway/storetest"
	events "github.com/mercadoalex/titanops/shared/titanops-events"
)

func TestCorrelationStoreIncidentContract(t *testing.T) {
	storetest.RunIncidentContract(t, func(t *testing.T, records []gateway.IncidentRecord) gateway.IncidentStore {
		s := gateway.NewCorrelationStore()
		s.SetOptions(events.Options{Now: storetest.Base.Add(time.Hour)})
		for _, r := range records {
			if err := s.AddIncident(context.Background(), r.Incident, r.Extra); err != nil {
				t.Fatal(err)
			}
		}
		return s
	})
}
