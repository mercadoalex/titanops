package events

import (
	"strings"
	"testing"
	"time"
)

func codes(vs []Violation) map[string]string {
	m := map[string]string{}
	for _, v := range vs {
		m[v.Field] = v.Code
	}
	return m
}

func TestValidateAcceptsValidEvent(t *testing.T) {
	if vs := Validate(validEvent(), opts()); len(vs) != 0 {
		t.Fatalf("unexpected violations: %v", vs)
	}
}

func TestValidateRejects(t *testing.T) {
	tests := []struct {
		name  string
		mut   func(*Event)
		field string
		code  string
	}{
		{"wrong schema version", func(e *Event) { e.SchemaVersion = 2 }, "schema_version", CodeUnknownValue},
		{"missing id", func(e *Event) { e.ID = "" }, "id", CodeRequired},
		{"id not uuid", func(e *Event) { e.ID = "inc-1733400000000" }, "id", CodeInvalidFormat},
		{"uuid v1", func(e *Event) { e.ID = "018f3c1e-7b2a-1c3d-9e4f-5a6b7c8d9e0f" }, "id", CodeInvalidFormat},
		{"upper case uuid", func(e *Event) { e.ID = strings.ToUpper(e.ID) }, "id", CodeInvalidFormat},
		{"zero time", func(e *Event) { e.Time = time.Time{} }, "time", CodeRequired},
		{"future time", func(e *Event) { e.Time = fixedNow.Add(6 * time.Minute) }, "time", CodeTimeSkew},
		{"stale time", func(e *Event) { e.Time = fixedNow.Add(-2 * time.Hour) }, "time", CodeTimeSkew},
		{"type one word", func(e *Event) { e.Type = "heartbeat" }, "type", CodeInvalidFormat},
		{"type upper", func(e *Event) { e.Type = "Earthworm.Missed" }, "type", CodeInvalidFormat},
		{"type too long", func(e *Event) { e.Type = "a." + strings.Repeat("b", MaxTypeLen) }, "type", CodeTooLong},
		{"unknown severity", func(e *Event) { e.Severity = "urgent" }, "severity", CodeUnknownValue},
		{"empty severity", func(e *Event) { e.Severity = "" }, "severity", CodeUnknownValue},
		{"unknown trust", func(e *Event) { e.TrustLevel = "trusted" }, "trust_level", CodeUnknownValue},
		{"module not in registry", func(e *Event) { e.Source.Module = "evilmod" }, "source.module", CodeUnknownValue},
		{"module bad format", func(e *Event) { e.Source.Module = "Quack!" }, "source.module", CodeInvalidFormat},
		{"no subject", func(e *Event) { e.Subject = Subject{} }, "subject", CodeRequired},
		{"pod without namespace", func(e *Event) { e.Subject = Subject{Pod: "p"} }, "subject.namespace", CodeRequired},
		{"namespace upper", func(e *Event) { e.Subject.Namespace = "Payments" }, "subject.namespace", CodeInvalidFormat},
		{"resource kind alone", func(e *Event) { e.Subject = Subject{Namespace: "a", ResourceKind: "Pod"} }, "subject.resource_kind", CodeRequired},
		{"too many evidence", func(e *Event) { e.Evidence = make([]Evidence, MaxEvidence+1) }, "evidence", CodeTooMany},
		{"evidence kind bad", func(e *Event) { e.Evidence[0].Kind = "Heartbeat Gap" }, "evidence[0].kind", CodeInvalidFormat},
		{"summary control chars", func(e *Event) { e.Evidence[0].Summary = "ok\nINJECTED" }, "evidence[0].summary", CodeControlChars},
		{"summary too long", func(e *Event) { e.Evidence[0].Summary = strings.Repeat("a", MaxSummaryLen+1) }, "evidence[0].summary", CodeTooLong},
		{"summary bad utf8", func(e *Event) { e.Evidence[0].Summary = "a\xffb" }, "evidence[0].summary", CodeInvalidFormat},
		{"summary private key", func(e *Event) { e.Evidence[0].Summary = "-----BEGIN RSA PRIVATE KEY-----" }, "evidence[0].summary", CodePossibleSecret},
		{"attribute value bearer", func(e *Event) {
			e.Evidence[0].Attributes["note"] = "Bearer abcdefghijklmnopqrstuvwxyz012345"
		}, "evidence[0].attributes.note", CodePossibleSecret},
		{"attribute value aws key", func(e *Event) { e.Evidence[0].Attributes["note"] = "AKIA" + "ABCDEFGHIJKLMNOP" }, "evidence[0].attributes.note", CodePossibleSecret},
		{"attribute value assignment", func(e *Event) { e.Evidence[0].Attributes["note"] = "password=hunter22" }, "evidence[0].attributes.note", CodePossibleSecret},
		{"attribute key secret", func(e *Event) { e.Evidence[0].Attributes["api_token"] = "x" }, "evidence[0].attributes.api_token", CodePossibleSecret},
		{"attribute key bad", func(e *Event) { e.Evidence[0].Attributes["Bad Key"] = "x" }, "evidence[0].attributes.<invalid key>", CodeInvalidFormat},
		{"attribute too long", func(e *Event) { e.Evidence[0].Attributes["note"] = strings.Repeat("a", MaxAttributeValueLen+1) }, "evidence[0].attributes.note", CodeTooLong},
		{"too many attributes", func(e *Event) {
			for i := 0; i <= MaxAttributes; i++ {
				e.Evidence[0].Attributes["k"+strings.Repeat("a", i)] = "v"
			}
		}, "evidence[0].attributes", CodeTooMany},
		{"too many labels", func(e *Event) {
			e.Labels = map[string]string{}
			for i := 0; i <= MaxLabels; i++ {
				e.Labels["k"+strings.Repeat("a", i)] = "v"
			}
		}, "labels", CodeTooMany},
		{"label key secret", func(e *Event) { e.Labels["password"] = "x" }, "labels.password", CodePossibleSecret},
		{"label value spaces", func(e *Event) { e.Labels["tier"] = "back end" }, "labels.tier", CodeInvalidFormat},
		{"label value too long", func(e *Event) { e.Labels["tier"] = strings.Repeat("a", 64) }, "labels.tier", CodeTooLong},
		{"fields add up too large", func(e *Event) {
			e.Evidence = nil
			for i := 0; i < MaxEvidence; i++ {
				ev := Evidence{Kind: "k", Summary: strings.Repeat("s", MaxSummaryLen), Attributes: map[string]string{}}
				for j := 0; j < MaxAttributes; j++ {
					ev.Attributes["key"+strings.Repeat("a", j)] = strings.Repeat("v", MaxAttributeValueLen)
				}
				e.Evidence = append(e.Evidence, ev)
			}
		}, "event", CodeTooLarge},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := validEvent()
			tc.mut(&e)
			got := codes(Validate(e, opts()))
			if got[tc.field] != tc.code {
				t.Fatalf("want %s=%s, got %v", tc.field, tc.code, got)
			}
		})
	}
}

func TestViolationsNeverEchoTheRejectedValue(t *testing.T) {
	e := validEvent()
	e.Evidence[0].Attributes["note"] = "password=SuperSecret99"
	e.Source.Module = "evil\nmodule"
	err := Check(e, opts())
	if err == nil {
		t.Fatal("expected error")
	}
	if strings.Contains(err.Error(), "SuperSecret99") || strings.Contains(err.Error(), "evil") {
		t.Fatalf("error echoes untrusted value: %v", err)
	}
}

func TestValidateBoundaryTimes(t *testing.T) {
	e := validEvent()
	e.Time = fixedNow.Add(DefaultMaxFutureSkew)
	if vs := Validate(e, opts()); len(vs) != 0 {
		t.Fatalf("exact skew limit should pass: %v", vs)
	}
	e.Time = fixedNow.Add(-DefaultMaxAge)
	if vs := Validate(e, opts()); len(vs) != 0 {
		t.Fatalf("exact max age should pass: %v", vs)
	}
	// custom window
	e.Time = fixedNow.Add(-10 * time.Minute)
	o := opts()
	o.MaxAge = 5 * time.Minute
	if codes(Validate(e, o))["time"] != CodeTimeSkew {
		t.Fatal("custom MaxAge not applied")
	}
}

func TestValidateCustomRegistry(t *testing.T) {
	e := validEvent()
	e.Source.Module = "newmodule"
	o := opts()
	o.Modules = map[string]struct{}{"newmodule": {}}
	if vs := Validate(e, o); len(vs) != 0 {
		t.Fatalf("custom registry not honored: %v", vs)
	}
	if codes(Validate(e, opts()))["source.module"] != CodeUnknownValue {
		t.Fatal("default registry should reject newmodule")
	}
}

func TestCheckReturnsAllViolations(t *testing.T) {
	e := Event{}
	err := Check(e, opts())
	ve, ok := err.(*ValidationError)
	if !ok || len(ve.Violations) < 6 {
		t.Fatalf("want many violations for an empty event, got %v", err)
	}
}

func TestSeverityRank(t *testing.T) {
	order := []Severity{SeverityInformational, SeverityLow, SeverityMedium, SeverityHigh, SeverityCritical}
	for i, s := range order {
		if s.Rank() != i+1 {
			t.Fatalf("%s rank %d", s, s.Rank())
		}
	}
	if Severity("x").Rank() != 0 {
		t.Fatal("unknown severity must rank 0")
	}
}
