package events

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	eventsv1 "github.com/mercadoalex/titanops/shared/titanops-events/gen/titanops/events/v1"
	"google.golang.org/protobuf/proto"
)

var update = flag.Bool("update", false, "rewrite golden files")

// goldenEvents is one event per module shape. Golden files pin the wire format: a change
// to the CloudEvents JSON or the protobuf bytes must be deliberate (run with -update and
// review the diff). The proto goldens also prove that bytes written by this version
// keep decoding in later versions.
func goldenEvents() map[string]Event {
	full := validEvent()
	minimal := Event{
		SchemaVersion: SchemaVersion, ID: "7d9c1a52-3b64-4e0f-8a1d-2f5e6b7c8d90",
		Time: fixedNow, Type: "tlapix.anomaly.detected", Severity: SeverityInformational,
		Source: Source{Module: "tlapix"}, TrustLevel: TrustUnauthenticated,
		Subject: Subject{Namespace: "default"},
	}
	resource := Event{
		SchemaVersion: SchemaVersion, ID: "018f3c1e-7b2a-7c3d-9e4f-5a6b7c8d9e10",
		Time: time.Date(2026, 12, 10, 11, 59, 59, 123456789, time.UTC), Type: "correlation.incident.opened",
		Severity: SeverityCritical, Source: Source{Module: "correlation"}, TrustLevel: TrustInternal,
		Subject:  Subject{Namespace: "payments", ResourceKind: "Deployment", ResourceName: "api"},
		Evidence: []Evidence{{Kind: "correlated_events", Summary: "3 events from 2 modules", Attributes: map[string]string{"count": "3", "modules": "earthworm.quack"}}},
	}
	return map[string]Event{"full": full, "minimal": minimal, "resource": resource, "incident": goldenIncident().ToEvent()}
}

func golden(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden (run go test -update): %v", err)
	}
	if !bytes.Equal(want, got) {
		t.Fatalf("%s differs from golden.\nwant: %s\ngot:  %s", name, want, got)
	}
}

func TestGoldenCloudEvents(t *testing.T) {
	for name, e := range goldenEvents() {
		t.Run(name, func(t *testing.T) {
			b, err := MarshalCloudEvent(e)
			if err != nil {
				t.Fatal(err)
			}
			var pretty bytes.Buffer
			if err := json.Indent(&pretty, b, "", "  "); err != nil {
				t.Fatal(err)
			}
			pretty.WriteByte('\n')
			golden(t, name+".cloudevent.json", pretty.Bytes())

			// The committed golden file must parse back to the same event.
			raw, _ := os.ReadFile(filepath.Join("testdata", name+".cloudevent.json"))
			back, err := ParseCloudEvent(raw)
			if err != nil {
				t.Fatal(err)
			}
			if !equalEvents(back, e) {
				t.Fatalf("golden does not round-trip:\n%+v\n%+v", back, e)
			}
		})
	}
}

func TestGoldenProto(t *testing.T) {
	for name, e := range goldenEvents() {
		t.Run(name, func(t *testing.T) {
			b, err := MarshalProto(e)
			if err != nil {
				t.Fatal(err)
			}
			golden(t, name+".pb.b64", []byte(base64.StdEncoding.EncodeToString(b)+"\n"))
			raw, _ := os.ReadFile(filepath.Join("testdata", name+".pb.b64"))
			dec, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
			if err != nil {
				t.Fatal(err)
			}
			back, err := UnmarshalProto(dec)
			if err != nil {
				t.Fatal(err)
			}
			if !equalEvents(back, e) {
				t.Fatalf("golden does not round-trip:\n%+v\n%+v", back, e)
			}
		})
	}
}

func TestGoldenEventsAreValid(t *testing.T) {
	for name, e := range goldenEvents() {
		if vs := Validate(e, opts()); len(vs) != 0 {
			t.Errorf("%s: %v", name, vs)
		}
	}
}

func equalEvents(a, b Event) bool {
	a.Time, b.Time = a.Time.UTC(), b.Time.UTC()
	if len(a.Evidence) == 0 {
		a.Evidence = nil
	}
	if len(b.Evidence) == 0 {
		b.Evidence = nil
	}
	if len(a.Labels) == 0 {
		a.Labels = nil
	}
	if len(b.Labels) == 0 {
		b.Labels = nil
	}
	for i := range a.Evidence {
		if len(a.Evidence[i].Attributes) == 0 {
			a.Evidence[i].Attributes = nil
		}
	}
	for i := range b.Evidence {
		if len(b.Evidence[i].Attributes) == 0 {
			b.Evidence[i].Attributes = nil
		}
	}
	return reflect.DeepEqual(a, b)
}

func TestProtoRejectsUnknownEnumValues(t *testing.T) {
	p := ToProto(validEvent())
	p.Severity = eventsv1.Severity(99)
	if _, err := FromProto(p); err == nil {
		t.Fatal("unknown severity should be rejected")
	}
	p = ToProto(validEvent())
	p.TrustLevel = eventsv1.TrustLevel(99)
	if _, err := FromProto(p); err == nil {
		t.Fatal("unknown trust level should be rejected")
	}
}

func TestProtoUnspecifiedEnumsFailValidation(t *testing.T) {
	p := ToProto(validEvent())
	p.Severity = eventsv1.Severity_SEVERITY_UNSPECIFIED
	p.TrustLevel = eventsv1.TrustLevel_TRUST_LEVEL_UNSPECIFIED
	e, err := FromProto(p)
	if err != nil {
		t.Fatal(err)
	}
	got := codes(Validate(e, opts()))
	if got["severity"] == "" || got["trust_level"] == "" {
		t.Fatalf("unspecified enums must fail validation: %v", got)
	}
}

func TestUnmarshalProtoLimits(t *testing.T) {
	if _, err := UnmarshalProto(make([]byte, MaxEncodedSize+1)); err == nil {
		t.Fatal("oversize input accepted")
	}
	if _, err := UnmarshalProto([]byte{0xff, 0xff, 0xff}); err == nil {
		t.Fatal("garbage accepted")
	}
	if _, err := FromProto(nil); err == nil {
		t.Fatal("nil accepted")
	}
}

func TestUnmarshalProtoIgnoresUnknownFieldsFromNewerSender(t *testing.T) {
	p := ToProto(validEvent())
	b, _ := proto.Marshal(p)
	b = append(b, 0xf8, 0x06, 0x01) // field 111, varint 1: unknown to v1
	e, err := UnmarshalProto(b)
	if err != nil {
		t.Fatal(err)
	}
	if e.ID != validEvent().ID {
		t.Fatal("known fields lost")
	}
}

func TestCloudEventEnvelope(t *testing.T) {
	ce, err := ToCloudEvent(validEvent())
	if err != nil {
		t.Fatal(err)
	}
	if ce.SpecVersion != "1.0" || ce.Type != CloudEventType || ce.Source != "/titanops/earthworm" ||
		ce.ID != validEvent().ID || ce.Subject != "pod/payments/api-7d9f" || ce.Severity != "high" ||
		ce.TrustLevel != "channel_authenticated" || ce.Namespace != "payments" {
		t.Fatalf("unexpected envelope: %+v", ce)
	}
}

func TestToCloudEventRefusesInvalidEvents(t *testing.T) {
	for name, mut := range map[string]func(*Event){
		"no id":      func(e *Event) { e.ID = "" },
		"no time":    func(e *Event) { e.Time = time.Time{} },
		"bad module": func(e *Event) { e.Source.Module = "nope" },
		"secret":     func(e *Event) { e.Labels["token"] = "x" },
	} {
		e := validEvent()
		mut(&e)
		if _, err := ToCloudEvent(e); err == nil {
			t.Errorf("%s: invalid event was wrapped", name)
		}
	}
}

func TestToCloudEventAllowsOldEvents(t *testing.T) {
	e := validEvent()
	e.Time = fixedNow.Add(-72 * time.Hour)
	if _, err := ToCloudEvent(e); err != nil {
		t.Fatalf("export of an old event must work: %v", err)
	}
}

func TestParseCloudEventRejects(t *testing.T) {
	good, err := MarshalCloudEvent(validEvent())
	if err != nil {
		t.Fatal(err)
	}
	replace := func(old, new string) []byte {
		s := string(good)
		if !strings.Contains(s, old) {
			t.Fatalf("fixture lacks %q", old)
		}
		return []byte(strings.Replace(s, old, new, 1))
	}
	tests := map[string][]byte{
		"wrong specversion":      replace(`"specversion":"1.0"`, `"specversion":"0.3"`),
		"wrong type":             replace(`"type":"io.titanops.event.v1"`, `"type":"io.titanops.event.v2"`),
		"source spoof":           replace(`"source":"/titanops/earthworm"`, `"source":"/titanops/quack"`),
		"severity ext mismatch":  replace(`"severity":"high","trustlevel"`, `"severity":"low","trustlevel"`),
		"trust ext mismatch":     replace(`"trustlevel":"channel_authenticated"`, `"trustlevel":"internal"`),
		"namespace ext mismatch": replace(`"namespace":"payments"}`, `"namespace":"other"}`),
		"bad time":               replace(`"time":"2026-12-10T11:59:00Z"`, `"time":"yesterday"`),
		"unknown field":          append(append([]byte{}, good[:len(good)-1]...), []byte(`,"command":"delete"}`)...),
		"trailing data":          append(append([]byte{}, good...), []byte(`{}`)...),
		"not json":               []byte("hello"),
		"oversize":               bytes.Repeat([]byte(" "), MaxCloudEventBytes+1),
	}
	for name, in := range tests {
		if _, err := ParseCloudEvent(in); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestParseThenValidateCatchesSpoofedContent(t *testing.T) {
	// A well-formed envelope is not a valid event. Validation is a separate, mandatory step.
	e := validEvent()
	e.Evidence[0].Attributes["note"] = "password=hunter22"
	ce := CloudEvent{
		SpecVersion: "1.0", ID: e.ID, Source: "/titanops/earthworm", Type: CloudEventType,
		Time: e.Time.Format(time.RFC3339Nano), Subject: subjectString(e.Subject), DataContentType: "application/json",
		Data:     CloudEventData{SchemaVersion: 1, EventType: e.Type, Severity: e.Severity, Source: e.Source, TrustLevel: e.TrustLevel, Subject: e.Subject, Evidence: e.Evidence, Labels: e.Labels},
		Severity: string(e.Severity), TrustLevel: string(e.TrustLevel), Namespace: e.Subject.Namespace,
	}
	b, _ := json.Marshal(ce)
	got, err := ParseCloudEvent(b)
	if err != nil {
		t.Fatal(err)
	}
	if Check(got, opts()) == nil {
		t.Fatal("secret-bearing event passed validation")
	}
}
