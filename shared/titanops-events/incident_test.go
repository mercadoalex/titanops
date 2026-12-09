package events

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"pgregory.net/rapid"
)

const v4ID = "7d9c1a52-3b64-4e0f-8a1d-2f5e6b7c8d90"

func goldenIncident() Incident {
	return Incident{
		ID:         "018f3c1e-7b2a-7c3d-9e4f-5a6b7c8d9e20",
		Time:       fixedNow.Add(-30 * time.Second),
		Severity:   SeverityCritical,
		Confidence: 87,
		Narrative:  "heartbeat gap on node-a followed by a denied exec in pod api-7d9f",
		Subject:    Subject{Namespace: "payments", Node: "node-a", Pod: "api-7d9f"},
		Modules:    []string{"earthworm", "ebeecontrol"},
		EventIDs: []string{
			"018f3c1e-7b2a-7c3d-9e4f-5a6b7c8d9e0f",
			v4ID,
		},
		Labels: map[string]string{"tier": "backend"},
	}
}

func idN(i int) string { return fmt.Sprintf("018f3c1e-7b2a-7c3d-9e4f-%012x", i) }

func TestIncidentGoldenIsValid(t *testing.T) {
	in := goldenIncident()
	if err := CheckIncident(in, opts()); err != nil {
		t.Fatal(err)
	}
	if err := Check(in.ToEvent(), opts()); err != nil {
		t.Fatal(err)
	}
}

func TestIncidentConfidenceBounds(t *testing.T) {
	for _, tc := range []struct {
		conf int
		ok   bool
	}{{-1, false}, {0, true}, {100, true}, {101, false}} {
		in := goldenIncident()
		in.Confidence = tc.conf
		err := CheckIncident(in, opts())
		if (err == nil) != tc.ok {
			t.Errorf("confidence %d: ok=%v err=%v", tc.conf, tc.ok, err)
		}
	}
}

func TestIncidentRejectsV4ID(t *testing.T) {
	in := goldenIncident()
	in.ID = v4ID
	if err := CheckIncident(in, opts()); err == nil {
		t.Fatal("a v4 incident id must be rejected")
	}
	// The event rules are unchanged: v4 ids are still valid event ids.
	e := validEvent()
	e.ID = v4ID
	if err := Check(e, opts()); err != nil {
		t.Fatalf("v4 event id must stay valid: %v", err)
	}
}

func TestIncidentLinkRules(t *testing.T) {
	in := goldenIncident()
	in.EventIDs = nil
	if CheckIncident(in, opts()) == nil {
		t.Error("no links accepted")
	}
	in = goldenIncident()
	in.EventIDs = []string{idN(1), idN(1)}
	if CheckIncident(in, opts()) == nil {
		t.Error("duplicate links accepted")
	}
	in = goldenIncident()
	in.EventIDs = []string{"not-an-id"}
	if CheckIncident(in, opts()) == nil {
		t.Error("malformed link accepted")
	}
	in = goldenIncident()
	in.Modules = []string{"earthworm", "earthworm"}
	if CheckIncident(in, opts()) == nil {
		t.Error("duplicate module accepted")
	}
}

func TestIncidentNarrativeScreen(t *testing.T) {
	in := goldenIncident()
	in.Narrative = strings.Repeat("a", MaxSummaryLen+1)
	if CheckIncident(in, opts()) == nil {
		t.Error("long narrative accepted")
	}
	in.Narrative = strings.Repeat("a", MaxSummaryLen)
	if err := CheckIncident(in, opts()); err != nil {
		t.Errorf("narrative at the limit rejected: %v", err)
	}
	in.Narrative = "bad\x1b[31mnews"
	if CheckIncident(in, opts()) == nil {
		t.Error("control characters accepted")
	}
	in.Narrative = "password=hunter22222"
	if CheckIncident(in, opts()) == nil {
		t.Error("secret accepted")
	}
}

func TestIncidentLinkCap(t *testing.T) {
	in := goldenIncident()
	in.EventIDs = nil
	for i := 0; i < 40; i++ {
		in.EventIDs = append(in.EventIDs, idN(i))
	}
	if err := CheckIncident(in, opts()); err != nil {
		t.Fatal(err)
	}
	e := in.ToEvent()
	if len(e.Evidence) != MaxEvidence {
		t.Fatalf("evidence items = %d, want %d", len(e.Evidence), MaxEvidence)
	}
	if got := e.Evidence[0].Attributes["events_total"]; got != "40" {
		t.Fatalf("events_total = %q, want 40", got)
	}
	if n := len(e.Evidence) - 1; n != 15 {
		t.Fatalf("links = %d, want 15", n)
	}
	if err := Check(e, opts()); err != nil {
		t.Fatal(err)
	}
	back, err := IncidentFromEvent(e)
	if err != nil {
		t.Fatal(err)
	}
	if len(back.EventIDs) != 15 || back.EventsTotal != 40 {
		t.Fatalf("back: %d ids, total %d", len(back.EventIDs), back.EventsTotal)
	}
	if err := CheckIncident(back, opts()); err != nil {
		t.Fatal(err)
	}
	// A truncated incident keeps its true count when it is written again.
	if got := back.ToEvent().Evidence[0].Attributes["events_total"]; got != "40" {
		t.Fatalf("second ToEvent: events_total = %q, want 40", got)
	}
	// Exactly 15 links are not truncated.
	in.EventIDs = in.EventIDs[:15]
	if got := in.ToEvent().Evidence[0].Attributes["events_total"]; got != "15" {
		t.Fatalf("events_total = %q, want 15", got)
	}
}

func TestIncidentToEventIsInternal(t *testing.T) {
	e := goldenIncident().ToEvent()
	if e.TrustLevel != TrustInternal || e.Source.Module != "correlation" || e.Type != IncidentType {
		t.Fatalf("%+v", e)
	}
	if CheckWire(e, opts()) == nil {
		t.Fatal("CheckWire must reject the internal incident event")
	}
}

func TestIncidentFromEventRejects(t *testing.T) {
	good := goldenIncident().ToEvent()
	for name, mut := range map[string]func(*Event){
		"type":     func(e *Event) { e.Type = "correlation.incident.opened" },
		"module":   func(e *Event) { e.Source.Module = "earthworm" },
		"trust":    func(e *Event) { e.TrustLevel = TrustUnauthenticated },
		"noevid":   func(e *Event) { e.Evidence = nil },
		"kind":     func(e *Event) { e.Evidence[0].Kind = "other" },
		"conf":     func(e *Event) { e.Evidence[0].Attributes["confidence"] = "high" },
		"total":    func(e *Event) { e.Evidence[0].Attributes["events_total"] = "1" },
		"badref":   func(e *Event) { e.Evidence[1].Kind = "other" },
		"emptyref": func(e *Event) { e.Evidence[1].Attributes = nil },
	} {
		e := good
		e.Evidence = append([]Evidence(nil), good.Evidence...)
		e.Evidence[0].Attributes = map[string]string{}
		for k, v := range good.Evidence[0].Attributes {
			e.Evidence[0].Attributes[k] = v
		}
		mut(&e)
		if _, err := IncidentFromEvent(e); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func genIncident() *rapid.Generator[Incident] {
	return rapid.Custom(func(t *rapid.T) Incident {
		in := Incident{
			Time:       fixedNow.Add(-time.Duration(rapid.Int64Range(0, int64(50*time.Minute)).Draw(t, "age"))),
			Severity:   rapid.SampledFrom([]Severity{SeverityInformational, SeverityLow, SeverityMedium, SeverityHigh, SeverityCritical}).Draw(t, "sev"),
			Confidence: rapid.IntRange(0, 100).Draw(t, "conf"),
			Narrative:  rapid.StringMatching(`[A-Za-z0-9 .,:;_-]{0,200}`).Draw(t, "narr"),
			Subject:    Subject{Namespace: rapid.StringMatching(`[a-z0-9]([a-z0-9-]{0,20}[a-z0-9])?`).Draw(t, "ns")},
			Modules:    rapid.SliceOfNDistinct(rapid.SampledFrom([]string{"tlapix", "earthworm", "quack", "ebeecontrol", "ollinai"}), 0, 5, rapid.ID[string]).Draw(t, "mods"),
		}
		id, err := NewUUIDv7At(in.Time, rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		in.ID = id
		n := rapid.IntRange(1, 15).Draw(t, "nlinks")
		for i := 0; i < n; i++ {
			in.EventIDs = append(in.EventIDs, idN(i))
		}
		if rapid.Bool().Draw(t, "labels") {
			in.Labels = map[string]string{"tier": rapid.StringMatching(`[A-Za-z0-9]{1,20}`).Draw(t, "lv")}
		}
		return in
	})
}

func TestPropertyIncidentRoundTrip(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		in := genIncident().Draw(t, "incident")
		if err := CheckIncident(in, opts()); err != nil {
			t.Fatalf("%v\n%+v", err, in)
		}
		e := in.ToEvent()
		if err := Check(e, opts()); err != nil {
			t.Fatalf("%v\n%+v", err, e)
		}
		if e.TrustLevel != TrustInternal {
			t.Fatalf("trust %q", e.TrustLevel)
		}
		if CheckWire(e, opts()) == nil {
			t.Fatal("CheckWire accepted an internal event")
		}
		back, err := IncidentFromEvent(e)
		if err != nil {
			t.Fatal(err)
		}
		if len(in.Modules) == 0 {
			in.Modules = nil
		}
		if !in.Time.Equal(back.Time) {
			t.Fatalf("time %v != %v", in.Time, back.Time)
		}
		back.Time = in.Time
		if !reflect.DeepEqual(in, back) {
			t.Fatalf("round trip:\n%+v\n%+v", in, back)
		}
	})
}

func TestPropertyIncidentLinkCap(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		in := goldenIncident()
		n := rapid.IntRange(1, 60).Draw(t, "n")
		in.EventIDs = nil
		for i := 0; i < n; i++ {
			in.EventIDs = append(in.EventIDs, idN(i))
		}
		e := in.ToEvent()
		if len(e.Evidence) > MaxEvidence {
			t.Fatalf("%d evidence items", len(e.Evidence))
		}
		if got := e.Evidence[0].Attributes["events_total"]; got != fmt.Sprint(n) {
			t.Fatalf("events_total %q for %d links", got, n)
		}
		if err := Check(e, opts()); err != nil {
			t.Fatal(err)
		}
	})
}

// UUID v7

var reV7 = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func v7Millis(id string) int64 {
	h := strings.ReplaceAll(id, "-", "")[:12]
	var ms int64
	for _, c := range h {
		ms = ms<<4 | int64(strings.IndexRune("0123456789abcdef", c))
	}
	return ms
}

func TestPropertyUUIDv7(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		ms := rapid.Int64Range(0, 1<<48-1).Draw(t, "ms")
		seed := rapid.SliceOfN(rapid.Byte(), 10, 10).Draw(t, "rand")
		id, err := NewUUIDv7At(time.UnixMilli(ms), strings.NewReader(string(seed)))
		if err != nil {
			t.Fatal(err)
		}
		if !reV7.MatchString(id) || !reUUID.MatchString(id) || !reUUIDv7.MatchString(id) {
			t.Fatalf("not a v7 uuid: %s", id)
		}
		if got := v7Millis(id); got != ms {
			t.Fatalf("time prefix %d, want %d", got, ms)
		}
	})
}

func TestNewUUIDv7Monotonic(t *testing.T) {
	prev := ""
	for i := 0; i < 20000; i++ {
		id := NewUUIDv7()
		if !reV7.MatchString(id) {
			t.Fatalf("bad id %q", id)
		}
		if id <= prev {
			t.Fatalf("not increasing: %s then %s", prev, id)
		}
		prev = id
	}
}

func TestNewUUIDv7ConcurrentUnique(t *testing.T) {
	var mu sync.Mutex
	seen := map[string]bool{}
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 2000; i++ {
				id := NewUUIDv7()
				mu.Lock()
				if seen[id] {
					t.Errorf("duplicate %s", id)
				}
				seen[id] = true
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
}

func TestV7StateClockStepsBackAndCarries(t *testing.T) {
	s := &v7State{}
	zero := strings.NewReader(strings.Repeat("\x00", 100))
	t0 := time.UnixMilli(1_700_000_000_000)
	a, _ := s.next(t0, zero)
	b, _ := s.next(t0, zero)                 // same ms
	c, _ := s.next(t0.Add(-time.Hour), zero) // clock went back
	if !(a < b && b < c) {
		t.Fatalf("not increasing: %s %s %s", a, b, c)
	}
	if v7Millis(c) != t0.UnixMilli() {
		t.Fatalf("timestamp must be held, got %d", v7Millis(c))
	}
	// Counter overflow carries into the millisecond.
	s = &v7State{ms: uint64(t0.UnixMilli()), hi: 0x0fff, lo: lo62}
	d, _ := s.next(t0, zero)
	if v7Millis(d) != t0.UnixMilli()+1 || !reV7.MatchString(d) {
		t.Fatalf("carry: %s", d)
	}
}

type failReader struct{}

func (failReader) Read([]byte) (int, error) { return 0, errors.New("no entropy") }

func TestUUIDv7RandomFailure(t *testing.T) {
	if id, err := NewUUIDv7At(fixedNow, failReader{}); err == nil || id != "" {
		t.Fatalf("got %q, %v", id, err)
	}
	if id, err := NewUUIDv7At(fixedNow, io.LimitReader(rand.Reader, 3)); err == nil || id != "" {
		t.Fatalf("short read: %q, %v", id, err)
	}
	if _, err := defaultV7.next(fixedNow, failReader{}); err == nil {
		t.Fatal("state form must fail too")
	}
	if _, err := NewUUIDv7At(time.UnixMilli(-1), rand.Reader); err == nil {
		t.Fatal("pre-1970 accepted")
	}
	if _, err := NewUUIDv7At(time.UnixMilli(1<<48), rand.Reader); err == nil {
		t.Fatal("time beyond 48 bits accepted")
	}
}

func TestUUIDv7KnownVector(t *testing.T) {
	// ms = 0x018f3c1e7b2a, hi = 0xabc, lo = 0x0123456789abcdef & lo62
	var b [10]byte
	binary.BigEndian.PutUint16(b[0:], 0xfabc)
	binary.BigEndian.PutUint64(b[2:], 0xc123456789abcdef)
	id, err := NewUUIDv7At(time.UnixMilli(0x018f3c1e7b2a), strings.NewReader(string(b[:])))
	if err != nil {
		t.Fatal(err)
	}
	if want := "018f3c1e-7b2a-7abc-8123-456789abcdef"; id != want {
		t.Fatalf("got %s, want %s", id, want)
	}
}
