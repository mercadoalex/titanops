package events

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

// Secret-looking fixtures are built from pieces so that scanners do not flag this file.
func secretProbes() map[string]string {
	tok := strings.Repeat("a1B2", 9) // 36 characters
	return map[string]string{
		"github ghp":          "gh" + "p_" + tok,
		"github gho":          "gh" + "o_" + tok,
		"github ghu":          "gh" + "u_" + tok,
		"github ghs":          "gh" + "s_" + tok,
		"github ghr":          "gh" + "r_" + tok,
		"github fine-grained": "github" + "_pat_" + strings.Repeat("a1B2", 6),
		"slack":               "xo" + "xb-" + "1234567890-abcdefghij",
		"gitlab":              "gl" + "pat-" + strings.Repeat("a1", 10),
		"sk key":              "s" + "k-" + strings.Repeat("a1", 12),
		"url credentials":     "postgres" + "://" + "u:" + "pw" + "@h/db",
		"url credentials 2":   "https" + "://" + "admin" + ":" + "hunter2" + "@example.org/x",
		"basic auth":          "Authorization" + ": Basic " + "dXNlcjpwYXNz",
		"bearer auth":         "Authorization" + ": Bearer " + "abc.def",
		"pwd assignment":      "pw" + "d=hunter22",
		"pwd prose":           "my pw" + "d is x",
		"zero width":          "pass" + "\u200b" + "word=hunter22",
	}
}

func TestSecretValueProbesAreRejected(t *testing.T) {
	for name, v := range secretProbes() {
		for _, where := range []string{"summary", "attribute"} {
			e := validEvent()
			field := "evidence[0].summary"
			if where == "summary" {
				e.Evidence[0].Summary = v
			} else {
				e.Evidence[0].Attributes["note"] = v
				field = "evidence[0].attributes.note"
			}
			vs := Validate(e, opts())
			if codes(vs)[field] == "" {
				t.Errorf("%s in %s: accepted", name, where)
			}
			if err := Check(e, opts()); err != nil && strings.Contains(err.Error(), v) {
				t.Errorf("%s: error echoes the value", name)
			}
		}
	}
}

func TestGitHubTokenAsLabelValueIsRejected(t *testing.T) {
	e := validEvent()
	e.Labels["tier"] = "gh" + "p_" + strings.Repeat("a1B2", 9)
	if codes(Validate(e, opts()))["labels.tier"] != CodePossibleSecret {
		t.Fatal("token in a label value accepted")
	}
}

func TestSecretKeys(t *testing.T) {
	rejected := []string{
		"password", "passwd", "pwd", "auth", "key", "api_key", "apikey", "private_key", "secret_key", "access_key",
		"token", "api_token", "auth_token", "authtoken", "secret", "client_secret", "credentials", "cookie",
		"authorization", "bearer", "ssh_key", "apiKey", "authToken", "db.password", "example.com/token",
		"pass" + "\u200b" + "word",
	}
	for _, k := range rejected {
		if !secretKey(k) {
			t.Errorf("secretKey(%q) = false", k)
		}
	}
	accepted := []string{
		"token_count", "tokens_per_second", "token_limit", "auth_failures", "auth_type", "cache_key", "key_count",
		"primary_key_index", "gap_seconds", "threshold_seconds", "keyboard", "monkey", "author", "authority",
		"tokenizer", "session_id", "latency_ms", "risk_score",
	}
	for _, k := range accepted {
		if secretKey(k) {
			t.Errorf("secretKey(%q) = true, false positive", k)
		}
	}
}

func TestBenignKeysAreAcceptedByValidate(t *testing.T) {
	e := validEvent()
	e.Evidence[0].Attributes["token_count"] = "1200"
	e.Evidence[0].Attributes["tokens_per_second"] = "35"
	e.Labels["cache_key_hits"] = "10"
	if vs := Validate(e, opts()); len(vs) != 0 {
		t.Fatalf("false positive: %v", vs)
	}
}

func TestSecretKeyProbesAreRejectedByValidate(t *testing.T) {
	for _, k := range []string{"auth", "pwd", "key", "api_key"} {
		e := validEvent()
		e.Evidence[0].Attributes[k] = "x"
		if codes(Validate(e, opts()))["evidence[0].attributes."+k] != CodePossibleSecret {
			t.Errorf("attribute key %q accepted", k)
		}
		e = validEvent()
		e.Labels[k] = "x"
		if codes(Validate(e, opts()))["labels."+k] != CodePossibleSecret {
			t.Errorf("label key %q accepted", k)
		}
	}
}

func TestBenignTextWithSecretWordsIsAccepted(t *testing.T) {
	for _, v := range []string{
		"basic configuration check failed", "token count is 1200", "authorization required for the pod",
		"task-abcdefghijklmnopqrstuvwxyz", "see https://example.org/docs", "ratio user:5 of host@node",
	} {
		e := validEvent()
		e.Evidence[0].Summary = v
		if vs := Validate(e, opts()); len(vs) != 0 {
			t.Errorf("%q rejected: %v", v, vs)
		}
	}
}

func TestUnicodeControlAndFormatCharactersAreRejected(t *testing.T) {
	for name, r := range map[string]string{
		"NEL": "\u0085", "line separator": "\u2028", "paragraph separator": "\u2029",
		"RLO": "\u202e", "LRE": "\u202a", "PDF": "\u202c", "LRI": "\u2066", "PDI": "\u2069",
		"zero width space": "\u200b", "zero width joiner": "\u200d", "BOM": "\ufeff", "soft hyphen": "\u00ad",
	} {
		e := validEvent()
		e.Evidence[0].Summary = "ok" + r + "text"
		if codes(Validate(e, opts()))["evidence[0].summary"] != CodeControlChars {
			t.Errorf("%s accepted in summary", name)
		}
		e = validEvent()
		e.Evidence[0].Attributes["note"] = "a" + r
		if codes(Validate(e, opts()))["evidence[0].attributes.note"] != CodeControlChars {
			t.Errorf("%s accepted in attribute value", name)
		}
	}
}

func TestFormatCharactersAreRejectedInIdentifiers(t *testing.T) {
	zw := "\u200b"
	mut := map[string]func(*Event){
		"type":            func(e *Event) { e.Type = "earthworm" + zw + ".heartbeat.missed" },
		"module":          func(e *Event) { e.Source.Module = "earth" + zw + "worm" },
		"namespace":       func(e *Event) { e.Subject.Namespace = "pay" + zw + "ments" },
		"kind":            func(e *Event) { e.Evidence[0].Kind = "heart" + zw + "beat" },
		"attribute key":   func(e *Event) { e.Evidence[0].Attributes["a"+zw+"b"] = "x" },
		"label key":       func(e *Event) { e.Labels["a"+zw+"b"] = "x" },
		"label value":     func(e *Event) { e.Labels["tier"] = "back" + zw + "end" },
		"bidi in pod":     func(e *Event) { e.Subject.Pod = "api\u202e" },
		"zero width id":   func(e *Event) { e.ID = e.ID[:8] + zw + e.ID[8:] },
		"instance bidi":   func(e *Event) { e.Source.Instance = "x\u2066" },
		"resource spaces": func(e *Event) { e.Subject.ResourceKind, e.Subject.ResourceName = "Pod", "a\u2028b" },
	}
	for name, m := range mut {
		e := validEvent()
		m(&e)
		if len(Validate(e, opts())) == 0 {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestErrorsNeverEchoNewlyRejectedValues(t *testing.T) {
	for name, v := range secretProbes() {
		e := validEvent()
		e.Evidence[0].Attributes["note"] = v
		e.Labels[v] = v
		if err := Check(e, opts()); err != nil && strings.Contains(err.Error(), v) {
			t.Errorf("%s: error echoes value", name)
		}
	}
}

// Trust and source.

func TestApplyIdentityOverwritesWireClaims(t *testing.T) {
	claim := validEvent()
	claim.TrustLevel = TrustInternal
	claim.Source = Source{Module: "titanops", Instance: "spoofed"}

	got := ApplyIdentity(claim, Identity{})
	if got.TrustLevel != TrustUnauthenticated {
		t.Fatalf("unauthenticated sender kept trust %q", got.TrustLevel)
	}
	if got.Source.Module != "titanops" {
		t.Fatal("unauthenticated module claim should stay visible as a claim")
	}

	got = ApplyIdentity(claim, Identity{Authenticated: true, Module: "quack", Instance: "quack-0"})
	if got.TrustLevel != TrustChannelAuthenticated || got.Source.Module != "quack" || got.Source.Instance != "quack-0" {
		t.Fatalf("identity not applied: %+v %q", got.Source, got.TrustLevel)
	}
	got = ApplyIdentity(claim, Identity{Authenticated: true, Module: "quack"})
	if got.Source.Instance != "spoofed" {
		t.Fatal("instance without identity value should be kept")
	}
	for _, id := range []Identity{{}, {Authenticated: true, Module: "quack"}} {
		if ApplyIdentity(claim, id).TrustLevel == TrustInternal {
			t.Fatal("ApplyIdentity must never produce internal")
		}
	}
}

func TestApplyIdentityDoesNotAliasInput(t *testing.T) {
	e := validEvent()
	got := ApplyIdentity(e, Identity{Authenticated: true, Module: "earthworm"})
	got.Labels["tier"] = "changed"
	got.Evidence[0].Attributes["gap_seconds"] = "0"
	if e.Labels["tier"] != "backend" || e.Evidence[0].Attributes["gap_seconds"] != "45" {
		t.Fatal("input was modified through the copy")
	}
}

// CloudEvents strictness.

func goodCE(t *testing.T) string {
	t.Helper()
	b, err := MarshalCloudEvent(validEvent())
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestParseCloudEventRejectsDuplicateAndCaseVariantKeys(t *testing.T) {
	good := goodCE(t)
	mustContain := func(s string) {
		if !strings.Contains(good, s) {
			t.Fatalf("fixture lacks %q", s)
		}
	}
	mustContain(`"severity":"high","trustlevel"`)
	mustContain(`"id":"`)
	mustContain(`"module":"earthworm"`)
	mustContain(`"tier":"backend"`)
	tests := map[string]string{
		"case variant top level id":   strings.Replace(good, `"id":"`, `"ID":"`, 1),
		"case variant extension":      strings.Replace(good, `"severity":"high","trustlevel"`, `"Severity":"high","trustlevel"`, 1),
		"case variant data key":       strings.Replace(good, `"module":"earthworm"`, `"Module":"earthworm"`, 1),
		"duplicate severity":          strings.Replace(good, `"severity":"high","trustlevel"`, `"severity":"low","severity":"high","trustlevel"`, 1),
		"duplicate id":                strings.Replace(good, `{"specversion"`, `{"id":"x","specversion"`, 1),
		"duplicate and variant":       strings.Replace(good, `"severity":"high","trustlevel"`, `"severity":"high","SEVERITY":"low","trustlevel"`, 1),
		"duplicate label key":         strings.Replace(good, `"tier":"backend"`, `"tier":"backend","tier":"other"`, 1),
		"duplicate nested data field": strings.Replace(good, `"module":"earthworm"`, `"module":"earthworm","module":"earthworm"`, 1),
	}
	for name, in := range tests {
		if in == good {
			t.Fatalf("%s: fixture not modified", name)
		}
		_, err := ParseCloudEvent([]byte(in))
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := ParseCloudEvent([]byte(good)); err != nil {
		t.Fatalf("canonical event rejected: %v", err)
	}
}

func TestParseCloudEventAllowsDifferentlyCasedMapKeys(t *testing.T) {
	// Label keys are data, not schema keys: "App" and "app" are different labels.
	e := validEvent()
	e.Labels = map[string]string{"App": "a", "app": "b"}
	b, err := MarshalCloudEvent(e)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseCloudEvent(b); err != nil {
		t.Fatalf("distinct label keys rejected: %v", err)
	}
}

func TestParseCloudEventRejectsSubjectMismatch(t *testing.T) {
	good := goodCE(t)
	if !strings.Contains(good, `"subject":"pod/payments/api-7d9f"`) {
		t.Fatal("fixture lacks subject")
	}
	for name, in := range map[string]string{
		"changed":  strings.Replace(good, `"subject":"pod/payments/api-7d9f"`, `"subject":"pod/evil/p"`, 1),
		"empty":    strings.Replace(good, `"subject":"pod/payments/api-7d9f",`, ``, 1),
		"appended": strings.Replace(good, `"subject":"pod/payments/api-7d9f"`, `"subject":"pod/payments/api-7d9f/x"`, 1),
	} {
		if _, err := ParseCloudEvent([]byte(in)); err == nil {
			t.Errorf("%s: subject mismatch accepted", name)
		}
	}
}

func TestParseErrorsDoNotEchoKeys(t *testing.T) {
	_, err := ParseCloudEvent([]byte(strings.Replace(goodCE(t), `"id":"`, `"IDSECRETKEY":"`, 1)))
	if err == nil || strings.Contains(err.Error(), "IDSECRETKEY") {
		t.Fatalf("unexpected error: %v", err)
	}
}

// Round trips at the edges.

func TestYearOutOfRangeIsRejectedEverywhere(t *testing.T) {
	e := validEvent()
	e.Time = time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
	if len(Validate(e, Options{Now: e.Time})) == 0 {
		t.Fatal("year 10000 passes Validate")
	}
	if _, err := ToCloudEvent(e); err == nil {
		t.Fatal("ToCloudEvent wrapped year 10000")
	}
	if _, err := MarshalCloudEvent(e); err == nil {
		t.Fatal("MarshalCloudEvent produced year 10000")
	}
	e.Time = time.Date(0, 12, 31, 0, 0, 0, 0, time.UTC) // year 0
	if _, err := ToCloudEvent(e); err == nil {
		t.Fatal("ToCloudEvent wrapped year 0")
	}
}

func TestToCloudEventOutputAlwaysParses(t *testing.T) {
	for _, tm := range []time.Time{
		fixedNow.Add(-72 * time.Hour),
		time.Date(1, 1, 2, 0, 0, 0, 0, time.UTC),
		time.Date(9999, 12, 31, 23, 59, 59, 999999999, time.UTC),
	} {
		e := validEvent()
		e.Time = tm
		b, err := MarshalCloudEvent(e)
		if err != nil {
			t.Fatalf("%v: %v", tm, err)
		}
		got, err := ParseCloudEvent(b)
		if err != nil {
			t.Fatalf("%v: output does not parse: %v", tm, err)
		}
		if !got.Time.Equal(tm) {
			t.Fatalf("time changed: %v vs %v", got.Time, tm)
		}
	}
	// The replay window is the receiver's rule: an old event parses but fails Validate.
	e := validEvent()
	e.Time = fixedNow.Add(-2 * time.Hour)
	b, _ := MarshalCloudEvent(e)
	got, err := ParseCloudEvent(b)
	if err != nil {
		t.Fatal(err)
	}
	if codes(Validate(got, opts()))["time"] != CodeTimeSkew {
		t.Fatal("receiver must still apply the age window")
	}
}

// nearLimitEvent fills an event up to just below MaxEncodedSize with the given character in
// the free text, so that tag and length overhead of the encoding matters.
func nearLimitEvent(t *testing.T, ch string) Event {
	t.Helper()
	e := validEvent()
	e.Evidence = nil
	for i := 0; i < MaxEvidence; i++ {
		ev := Evidence{Kind: "k", Summary: strings.Repeat(ch, MaxSummaryLen/len(ch)), Attributes: map[string]string{}}
		e.Evidence = append(e.Evidence, ev)
	}
	for i := 0; i < MaxEvidence; i++ {
		for j := 0; j < MaxAttributes; j++ {
			e.Evidence[i].Attributes["a"+strings.Repeat("b", j)] = strings.Repeat(ch, MaxAttributeValueLen/len(ch))
			if len(Validate(e, opts())) != 0 {
				delete(e.Evidence[i].Attributes, "a"+strings.Repeat("b", j))
				return e
			}
		}
	}
	t.Fatal("event never reached the limit")
	return e
}

func TestEventsNearTheSizeLimitRoundTrip(t *testing.T) {
	for name, ch := range map[string]string{"plain": "x", "quote": `"`, "backslash": `\`, "angle": "<", "ampersand": "&", "multibyte": "é"} {
		e := nearLimitEvent(t, ch)
		if vs := Validate(e, opts()); len(vs) != 0 {
			t.Fatalf("%s: setup is invalid: %v", name, vs)
		}
		pb, err := MarshalProto(e)
		if err != nil {
			t.Fatal(err)
		}
		if len(pb) > MaxEncodedSize || len(pb) < MaxEncodedSize-2*MaxAttributeValueLen {
			t.Fatalf("%s: encoded size %d is not near the limit", name, len(pb))
		}
		if _, err := UnmarshalProto(pb); err != nil {
			t.Fatalf("%s: valid event does not decode: %v", name, err)
		}
		js, err := MarshalCloudEvent(e)
		if err != nil {
			t.Fatal(err)
		}
		if len(js) > MaxCloudEventBytes {
			t.Fatalf("%s: JSON of %d bytes exceeds the parse limit", name, len(js))
		}
		if bytes.ContainsAny(js, "\n") {
			t.Fatalf("%s: JSON has a newline", name)
		}
		if _, err := ParseCloudEvent(js); err != nil {
			t.Fatalf("%s: valid event does not parse: %v", name, err)
		}
	}
}

func TestEncodedSizeBoundIsExact(t *testing.T) {
	e := nearLimitEvent(t, "x")
	// One more attribute of any size over the remaining room must be rejected.
	last := &e.Evidence[MaxEvidence-1]
	last.Attributes["zz"] = strings.Repeat("y", MaxAttributeValueLen)
	last.Attributes["zy"] = strings.Repeat("y", MaxAttributeValueLen)
	if codes(Validate(e, opts()))["event"] != CodeTooLarge {
		t.Fatal("oversize event accepted")
	}
}
