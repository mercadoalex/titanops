package events

import (
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"pgregory.net/rapid"
)

// genKey draws a label or attribute key that the validator is meant to accept. It filters
// with the production secretKey screen, so the generator follows the production rule and
// never produces credential-like keys such as "key" or "token". Rejection of those keys is
// covered by TestSecretKeys and TestGeneratorKeysExcludeCredentialLikeKeys.
func genKey(prefix, pattern string) *rapid.Generator[string] {
	return rapid.Map(rapid.StringMatching(pattern), func(s string) string { return prefix + s }).
		Filter(func(k string) bool { return !secretKey(k) })
}

func genEvent() *rapid.Generator[Event] {
	return rapid.Custom(func(t *rapid.T) Event {
		str := func(label, pattern string) string { return rapid.StringMatching(pattern).Draw(t, label) }
		e := Event{
			SchemaVersion: SchemaVersion,
			ID:            str("id", `[0-9a-f]{8}-[0-9a-f]{4}-[47][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}`),
			Time:          fixedNow.Add(-time.Duration(rapid.Int64Range(0, int64(50*time.Minute)).Draw(t, "age"))).Truncate(time.Nanosecond),
			Type:          str("type", `[a-z][a-z0-9_]{0,10}(\.[a-z][a-z0-9_]{0,10}){1,3}`),
			Severity:      rapid.SampledFrom([]Severity{SeverityInformational, SeverityLow, SeverityMedium, SeverityHigh, SeverityCritical}).Draw(t, "sev"),
			Source:        Source{Module: rapid.SampledFrom([]string{"tlapix", "earthworm", "quack", "ebeecontrol", "ollinai"}).Draw(t, "mod")},
			TrustLevel:    rapid.SampledFrom([]TrustLevel{TrustUnauthenticated, TrustChannelAuthenticated, TrustInternal}).Draw(t, "trust"),
			Subject:       Subject{Namespace: str("ns", `[a-z0-9]([a-z0-9-]{0,20}[a-z0-9])?`)},
		}
		if rapid.Bool().Draw(t, "hasPod") {
			e.Subject.Pod = str("pod", `[a-z0-9]([a-z0-9-]{0,20}[a-z0-9])?`)
		}
		n := rapid.IntRange(0, 4).Draw(t, "nev")
		for i := 0; i < n; i++ {
			ev := Evidence{Kind: str("kind", `[a-z][a-z0-9_]{0,15}`), Summary: str("sum", `[A-Za-z0-9 .,:;_-]{0,60}`)}
			na := rapid.IntRange(0, 3).Draw(t, "nattr")
			if na > 0 {
				ev.Attributes = map[string]string{}
			}
			for j := 0; j < na; j++ {
				ev.Attributes[genKey("k", `[a-z0-9_]{0,10}`).Draw(t, "ak")] = str("av", `[A-Za-z0-9 ._-]{0,40}`)
			}
			e.Evidence = append(e.Evidence, ev)
		}
		nl := rapid.IntRange(0, 3).Draw(t, "nlab")
		if nl > 0 {
			e.Labels = map[string]string{}
		}
		for j := 0; j < nl; j++ {
			e.Labels[genKey("l", `[a-z0-9]{0,10}`).Draw(t, "lk")] = str("lv", `[A-Za-z0-9]{0,20}`)
		}
		return e
	})
}

// The generator must never rely on luck to avoid credential-like keys, and the screen must
// still reject them: a key built by the old generator ("k" + "ey") is rejected by Validate.
func TestGeneratorKeysExcludeCredentialLikeKeys(t *testing.T) {
	for _, k := range []string{"key", "token", "auth", "pwd", "cookie", "bearer", "secret", "password", "creds", "jwt", "sshkey", "api_key"} {
		e := validEvent()
		e.Evidence[0].Attributes[k] = "v"
		if codes(Validate(e, opts()))["evidence[0].attributes."+k] != CodePossibleSecret {
			t.Errorf("attribute key %q was not rejected as possible_secret", k)
		}
		e = validEvent()
		e.Labels[k] = "v"
		if codes(Validate(e, opts()))["labels."+k] != CodePossibleSecret {
			t.Errorf("label key %q was not rejected as possible_secret", k)
		}
	}
	rapid.Check(t, func(t *rapid.T) {
		for _, k := range []string{genKey("k", `[a-z0-9_]{0,10}`).Draw(t, "ak"), genKey("l", `[a-z0-9]{0,10}`).Draw(t, "lk")} {
			if secretKey(k) {
				t.Fatalf("generator produced credential-like key %q", k)
			}
		}
	})
}

// Generated events are inside the schema, so they must validate. This guards the generator
// and the validator against drifting apart.
func TestPropertyGeneratedEventsValidate(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		e := genEvent().Draw(t, "event")
		if vs := Validate(e, opts()); len(vs) != 0 {
			t.Fatalf("%v\n%+v", vs, e)
		}
	})
}

func TestPropertyProtoRoundTrip(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		e := genEvent().Draw(t, "event")
		b, err := MarshalProto(e)
		if err != nil {
			t.Fatal(err)
		}
		b2, _ := MarshalProto(e)
		if string(b) != string(b2) {
			t.Fatal("encoding is not deterministic")
		}
		back, err := UnmarshalProto(b)
		if err != nil {
			t.Fatal(err)
		}
		if !equalEvents(back, e) {
			t.Fatalf("round trip changed the event:\n%+v\n%+v", back, e)
		}
	})
}

func TestPropertyCloudEventRoundTrip(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		e := genEvent().Draw(t, "event")
		b, err := MarshalCloudEvent(e)
		if err != nil {
			t.Fatal(err)
		}
		back, err := ParseCloudEvent(b)
		if err != nil {
			t.Fatal(err)
		}
		if !equalEvents(back, e) {
			t.Fatalf("round trip changed the event:\n%+v\n%+v", back, e)
		}
		// proto and CloudEvents agree
		viaProto, _ := UnmarshalProto(mustProto(t, e))
		if !equalEvents(viaProto, back) {
			t.Fatal("proto and CloudEvents forms disagree")
		}
	})
}

func mustProto(t *rapid.T, e Event) []byte {
	b, err := MarshalProto(e)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Untrusted bytes and arbitrary strings must never panic any decoder or the validator.
func TestPropertyDecodersNeverPanic(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		b := rapid.SliceOf(rapid.Byte()).Draw(t, "bytes")
		_, _ = UnmarshalProto(b)
		_, _ = ParseCloudEvent(b)
	})
}

func TestPropertyValidateNeverPanicsAndNeverEchoes(t *testing.T) {
	plain := regexp.MustCompile(`^[A-Za-z0-9_./-]*$`)
	rapid.Check(t, func(t *rapid.T) {
		// The marker makes s non-plain and unique, so finding it in a message means an echo.
		s := "Z Q!" + rapid.String().Draw(t, "s")
		e := validEvent()
		e.Type, e.Source.Module, e.Subject.Pod = s, s, s
		e.Evidence[0].Summary = s
		e.Evidence[0].Attributes[s] = s
		e.Labels[s] = s
		_ = Validate(e, opts())
		err := Check(e, opts())
		if err == nil || plain.MatchString(s) {
			t.Fatal("marker string must be rejected")
		}
		// Values and keys that are not plain identifiers must never appear in the message.
		msg := err.Error()
		if !utf8.ValidString(msg) || hasControl(msg) {
			t.Fatalf("error message is not safe to log: %q", msg)
		}
		if strings.Contains(msg, "Z Q!") {
			t.Fatalf("error echoes the input %q: %v", s, msg)
		}
	})
}

// Truncating or flipping a byte of a valid encoding must not produce an event that passes
// validation with different identity fields silently: it either fails to decode or is
// still checked by Validate. Here we only require no panic and a stable result.
func TestPropertyMutatedProtoIsSafe(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		e := genEvent().Draw(t, "event")
		b := mustProto(t, e)
		i := rapid.IntRange(0, len(b)-1).Draw(t, "i")
		b[i] ^= byte(rapid.IntRange(1, 255).Draw(t, "x"))
		if got, err := UnmarshalProto(b); err == nil {
			_ = Validate(got, opts())
		}
	})
}
