// Package storetest holds the contract suite of gateway.IncidentStore. Every
// implementation (the in-memory store, the engine adapter, a future PostgreSQL store) runs
// the same suite, so the API behaves the same whatever backs it.
package storetest

import (
	"context"
	"fmt"
	"reflect"
	"regexp"
	"testing"
	"time"

	"github.com/mercadoalex/titanops/gateway"
	events "github.com/mercadoalex/titanops/shared/titanops-events"
)

// Base is the time of the first seed incident. A store that validates times needs a clock
// near it (events.Options{Now: Base}).
var Base = time.Date(2030, 1, 2, 3, 0, 0, 0, time.UTC)

func rec(n int, offset time.Duration, conf int, mods []string, extra gateway.IncidentExtra) gateway.IncidentRecord {
	return gateway.IncidentRecord{
		Incident: events.Incident{
			ID:         fmt.Sprintf("0190a1b2-c3d4-7e5f-8a6b-7c8d9e0f1a%02x", n),
			Time:       Base.Add(offset),
			Severity:   events.SeverityHigh,
			Subject:    events.Subject{Node: "node-1"},
			Confidence: conf,
			Narrative:  fmt.Sprintf("Incident %d", n),
			Modules:    mods,
			EventIDs:   []string{fmt.Sprintf("0190a1b2-c3d4-4e5f-8a6b-7c8d9e0f1b%02x", n)},
		},
		Extra: extra,
	}
}

// Seed returns the incidents every factory must load. Ids are a1..a5. Two pairs tie on the
// time (a2, a3) and on the confidence (a2, a5, and a1, a3), so the tie break by id shows.
func Seed() []gateway.IncidentRecord {
	return []gateway.IncidentRecord{
		rec(1, 0, 50, []string{"earthworm", "ollinai"}, gateway.IncidentExtra{MatchedAttrs: []string{"node"}}),
		rec(2, time.Minute, 90, []string{"earthworm", "ebeecontrol"}, gateway.IncidentExtra{MatchedAttrs: []string{"node", "pod"}}),
		rec(3, time.Minute, 50, []string{"ollinai", "tlapix"}, gateway.IncidentExtra{}),
		rec(4, 2*time.Minute, 70, []string{"ebeecontrol", "tlapix"}, gateway.IncidentExtra{MatchedAttrs: []string{"namespace"}, ActionTaken: true, ActionOutcome: "success"}),
		rec(5, 2*time.Minute, 90, []string{"earthworm", "tlapix"}, gateway.IncidentExtra{ActionOutcome: "failed"}),
	}
}

func id(n int) string { return fmt.Sprintf("0190a1b2-c3d4-7e5f-8a6b-7c8d9e0f1a%02x", n) }

func ids(p gateway.IncidentPage) []string {
	out := []string{}
	for _, r := range p.Items {
		out = append(out, r.Incident.ID)
	}
	return out
}

func idList(ns ...int) []string {
	out := []string{}
	for _, n := range ns {
		out = append(out, id(n))
	}
	return out
}

// Factory builds a store that holds exactly the given records, and a store with none when
// the slice is empty.
type Factory func(t *testing.T, records []gateway.IncidentRecord) gateway.IncidentStore

// RunIncidentContract runs the contract suite against stores from newStore.
func RunIncidentContract(t *testing.T, newStore Factory) {
	ctx := context.Background()
	list := func(t *testing.T, s gateway.IncidentStore, q gateway.IncidentQuery) gateway.IncidentPage {
		t.Helper()
		p, err := s.ListIncidents(ctx, q)
		if err != nil {
			t.Fatalf("ListIncidents: %v", err)
		}
		return p
	}
	seeded := func(t *testing.T) gateway.IncidentStore { t.Helper(); return newStore(t, Seed()) }

	t.Run("empty store returns an empty page", func(t *testing.T) {
		if p := list(t, newStore(t, nil), gateway.IncidentQuery{}); len(p.Items) != 0 {
			t.Fatalf("got %d items", len(p.Items))
		}
	})

	t.Run("ids are UUID v7", func(t *testing.T) {
		v7 := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
		for _, id := range ids(list(t, seeded(t), gateway.IncidentQuery{})) {
			if !v7.MatchString(id) {
				t.Fatalf("incident id %q is not a lowercase UUID v7", id)
			}
		}
	})

	t.Run("order is total and stable for every sort", func(t *testing.T) {
		s := seeded(t)
		want := map[gateway.IncidentSort][]string{
			gateway.SortDetectedAtDesc: idList(4, 5, 2, 3, 1),
			gateway.SortDetectedAtAsc:  idList(1, 2, 3, 4, 5),
			gateway.SortConfidenceDesc: idList(2, 5, 4, 1, 3),
			gateway.SortConfidenceAsc:  idList(1, 3, 4, 2, 5),
		}
		for sort, w := range want {
			for i := 0; i < 2; i++ {
				if got := ids(list(t, s, gateway.IncidentQuery{Sort: sort})); !reflect.DeepEqual(got, w) {
					t.Errorf("sort %s: got %v, want %v", sort, got, w)
				}
			}
		}
	})

	t.Run("default sort is newest first", func(t *testing.T) {
		if got, w := ids(list(t, seeded(t), gateway.IncidentQuery{})), idList(4, 5, 2, 3, 1); !reflect.DeepEqual(got, w) {
			t.Fatalf("got %v, want %v", got, w)
		}
	})

	t.Run("limit is honored and never above the cap", func(t *testing.T) {
		s := seeded(t)
		if got, w := ids(list(t, s, gateway.IncidentQuery{Limit: 2})), idList(4, 5); !reflect.DeepEqual(got, w) {
			t.Fatalf("limit 2: got %v, want %v", got, w)
		}
		if n := len(list(t, s, gateway.IncidentQuery{Limit: gateway.MaxIncidentQueryLimit * 10}).Items); n != 5 {
			t.Fatalf("huge limit: %d items, want 5", n)
		}
	})

	t.Run("filters", func(t *testing.T) {
		s := seeded(t)
		cases := []struct {
			name string
			q    gateway.IncidentQuery
			want []string
		}{
			{"after is strict", gateway.IncidentQuery{After: Base.Add(time.Minute), Sort: gateway.SortDetectedAtAsc}, idList(4, 5)},
			{"min confidence is inclusive", gateway.IncidentQuery{MinConfidence: 70, Sort: gateway.SortDetectedAtAsc}, idList(2, 4, 5)},
			{"any of the modules", gateway.IncidentQuery{Modules: []string{"ebeecontrol", "ollinai"}, Sort: gateway.SortDetectedAtAsc}, idList(1, 2, 3, 4)},
			{"no match", gateway.IncidentQuery{Modules: []string{"quack"}}, idList()},
			{"all filters", gateway.IncidentQuery{After: Base, MinConfidence: 60, Modules: []string{"tlapix"}, Sort: gateway.SortDetectedAtAsc}, idList(4, 5)},
		}
		for _, c := range cases {
			if got := ids(list(t, s, c.q)); !reflect.DeepEqual(got, c.want) {
				t.Errorf("%s: got %v, want %v", c.name, got, c.want)
			}
		}
	})

	t.Run("position walks every sort without gaps or repeats", func(t *testing.T) {
		s := seeded(t)
		for _, sort := range []gateway.IncidentSort{gateway.SortDetectedAtDesc, gateway.SortDetectedAtAsc, gateway.SortConfidenceDesc, gateway.SortConfidenceAsc} {
			full := ids(list(t, s, gateway.IncidentQuery{Sort: sort}))
			var walked []string
			var pos *gateway.IncidentPosition
			for guard := 0; guard < 10; guard++ {
				p := list(t, s, gateway.IncidentQuery{Sort: sort, Limit: 2, Position: pos})
				if len(p.Items) == 0 {
					break
				}
				walked = append(walked, ids(p)...)
				last := p.Items[len(p.Items)-1].Incident
				key := int64(last.Confidence)
				if sort.ByTime() {
					key = last.Time.UnixNano()
				}
				pos = &gateway.IncidentPosition{Key: key, ID: last.ID}
			}
			if !reflect.DeepEqual(walked, full) {
				t.Errorf("sort %s: walked %v, want %v", sort, walked, full)
			}
		}
	})

	t.Run("fields survive", func(t *testing.T) {
		p := list(t, seeded(t), gateway.IncidentQuery{Sort: gateway.SortDetectedAtAsc})
		for i, want := range Seed() {
			got := p.Items[i]
			if got.Incident.ID != want.Incident.ID || !got.Incident.Time.Equal(want.Incident.Time) ||
				got.Incident.Confidence != want.Incident.Confidence || got.Incident.Narrative != want.Incident.Narrative {
				t.Errorf("item %d: incident %+v, want %+v", i, got.Incident, want.Incident)
			}
			if !reflect.DeepEqual(got.Incident.Modules, want.Incident.Modules) {
				t.Errorf("item %d: modules %v, want %v", i, got.Incident.Modules, want.Incident.Modules)
			}
			if len(got.Extra.MatchedAttrs) != len(want.Extra.MatchedAttrs) || (len(want.Extra.MatchedAttrs) > 0 && !reflect.DeepEqual(got.Extra.MatchedAttrs, want.Extra.MatchedAttrs)) ||
				got.Extra.ActionTaken != want.Extra.ActionTaken || got.Extra.ActionOutcome != want.Extra.ActionOutcome {
				t.Errorf("item %d: extra %+v, want %+v", i, got.Extra, want.Extra)
			}
		}
	})

	t.Run("a cancelled context is an error, not an empty page", func(t *testing.T) {
		c, cancel := context.WithCancel(ctx)
		cancel()
		if _, err := seeded(t).ListIncidents(c, gateway.IncidentQuery{}); err == nil {
			t.Fatal("expected an error")
		}
	})
}
