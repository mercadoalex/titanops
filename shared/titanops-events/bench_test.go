package events

import (
	"strings"
	"testing"
)

// fullEvent builds an event that fills every evidence slot with attributes of the given
// character, without checking the size limit. It is accepted by Validate when ch is
// plain text and the total stays under the limit.
func fullEvent(ch string, attrs int) Event {
	e := validEvent()
	e.Evidence = nil
	for i := 0; i < MaxEvidence; i++ {
		ev := Evidence{Kind: "k", Summary: strings.Repeat(ch, MaxSummaryLen/len(ch)), Attributes: map[string]string{}}
		for j := 0; j < attrs; j++ {
			ev.Attributes["a"+strings.Repeat("b", j)] = strings.Repeat(ch, MaxAttributeValueLen/len(ch))
		}
		e.Evidence = append(e.Evidence, ev)
	}
	return e
}

func BenchmarkValidateTypical(b *testing.B) {
	e := validEvent()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		Validate(e, opts())
	}
}

func BenchmarkValidateNearLimit(b *testing.B) {
	e := fullEvent("x", 5)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		Validate(e, opts())
	}
}

func BenchmarkValidateNearLimitNonASCII(b *testing.B) {
	e := fullEvent("é", 5)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		Validate(e, opts())
	}
}

func BenchmarkLooksLikeSecret(b *testing.B) {
	s := strings.Repeat("hello world, status ok ", 22)
	b.SetBytes(int64(len(s)))
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		looksLikeSecret(s)
	}
}

// TestSecretGuardsMatchRegexps checks that the guarded screen gives the same answer as
// running every regexp, on fragments that are built to hit each guard and each pattern.
func TestSecretGuardsMatchRegexps(t *testing.T) {
	frags := []string{
		"-----BEGIN RSA PRIVATE KEY-----", "-----BEGIN ", "Bearer ", "bearer", "BEARER abcdefghijklmnop1234", "AKIA", "AKIA" + "ABCDEFGHIJKLMNOP",
		"eyJhbGciOiJIUzI1NiJ9", ".", "eyJzdWIiOiIxMjM0NTY3ODkwIn0", "password", "Passwd", "PWD", "pwd is", "secret", "Token",
		"api_key", "API-KEY", "apikey", "=", ":", " ", "hunter22", "ghp_", "gh", "_", "abcdefghijklmnopqrstuvwxyz0123",
		"github_pat_", "xoxb-", "1234567890-abc", "glpat-", "sk-", "http://", "https://", "user", "user:pw", "@", "host",
		"Authorization", "Basic ", "dXNlcjpwYXNz", "-", "x", "hello", "ſecret", "toKen", "\u212aey", "p", "B", "é",
	}
	state := uint64(88172645463325252)
	next := func() int {
		state ^= state << 13
		state ^= state >> 7
		state ^= state << 17
		return int(state >> 33)
	}
	iterations := 20000
	if testing.Short() {
		iterations = 2000
	}
	for i := 0; i < iterations; i++ {
		var sb strings.Builder
		for n := 1 + next()%6; n > 0; n-- {
			sb.WriteString(frags[next()%len(frags)])
		}
		s := stripFormat(sb.String())
		if got, want := looksLikeSecret(s), matchSecretPatterns(s); got != want {
			t.Fatalf("%q: guarded=%v regexps=%v", s, got, want)
		}
	}
	for _, f := range frags {
		if got, want := looksLikeSecret(f), matchSecretPatterns(f); got != want {
			t.Fatalf("%q: guarded=%v regexps=%v", f, got, want)
		}
	}
}

// TestValidateNearLimitAllocations guards the cost of Validate without a
// wall-clock bound: the allocation count is deterministic and the screen of plain text
// must not allocate per byte or per pattern.
func TestValidateNearLimitAllocations(t *testing.T) {
	e := fullEvent("x", 5)
	if vs := Validate(e, opts()); len(vs) != 0 {
		t.Fatalf("setup is invalid: %v", vs)
	}
	allocs := testing.AllocsPerRun(3, func() { Validate(e, opts()) })
	if allocs > 6000 {
		t.Fatalf("Validate made %.0f allocations on a near-limit event", allocs)
	}
}
