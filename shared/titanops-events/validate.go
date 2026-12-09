package events

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"
)

// Limits. They bound the memory and the log volume one event can cause, and the
// text that can later reach a human reader or a model. Changing a limit is a
// schema decision: record it in docs/decisions.md.
const (
	MaxEncodedSize       = 64 * 1024 // bytes, for the protobuf encoding of an event (checked with the real encoded size)
	MaxEvidence          = 16
	MaxAttributes        = 16 // per evidence item
	MaxLabels            = 32
	MaxTypeLen           = 128
	MaxNameLen           = 253
	MaxLabelValueLen     = 63
	MaxSummaryLen        = 1024
	MaxAttributeValueLen = 512

	// DefaultMaxFutureSkew is how far ahead of the receiver's clock an event time may be.
	DefaultMaxFutureSkew = 5 * time.Minute
	// DefaultMaxAge is how old an event time may be. Older events are rejected, which
	// bounds the replay window together with event-id deduplication in the receiver.
	DefaultMaxAge = time.Hour
)

// Violation codes.
const (
	CodeRequired       = "required"
	CodeTooLong        = "too_long"
	CodeTooMany        = "too_many"
	CodeTooLarge       = "too_large"
	CodeInvalidFormat  = "invalid_format"
	CodeUnknownValue   = "unknown_value"
	CodeControlChars   = "control_characters"
	CodePossibleSecret = "possible_secret"
	CodeTimeSkew       = "time_skew"
)

// DefaultModules is the module registry used when Options.Modules is nil. A new
// module is added here (and in docs) rather than by changing the schema.
var DefaultModules = map[string]struct{}{
	"tlapix": {}, "earthworm": {}, "ebeecontrol": {}, "quack": {},
	"correlation": {}, "ollinai": {}, "db-sensor-operator": {}, "titanops": {},
}

// Options tunes Validate. The zero value is valid and uses the defaults.
type Options struct {
	// Now is the receiver's clock. Zero means time.Now().
	Now time.Time
	// Modules is the allowed set of Source.Module values. Nil means DefaultModules.
	Modules map[string]struct{}
	// MaxFutureSkew and MaxAge bound Event.Time. Zero means the defaults.
	MaxFutureSkew time.Duration
	MaxAge        time.Duration
}

// Violation is one failed rule. It never contains the rejected value, because the
// value is untrusted and may be a secret or a log-injection attempt.
type Violation struct {
	Field   string
	Code    string
	Message string
}

func (v Violation) Error() string { return fmt.Sprintf("%s: %s (%s)", v.Field, v.Message, v.Code) }

// ValidationError is the error returned by Check.
type ValidationError struct{ Violations []Violation }

func (e *ValidationError) Error() string {
	parts := make([]string, len(e.Violations))
	for i, v := range e.Violations {
		parts[i] = v.Error()
	}
	return "invalid event: " + strings.Join(parts, "; ")
}

// Check runs Validate and returns a *ValidationError, or nil if the event is valid.
func Check(e Event, opts Options) error {
	if v := Validate(e, opts); len(v) > 0 {
		return &ValidationError{Violations: v}
	}
	return nil
}

var (
	reUUID      = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[47][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	reType      = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*){1,5}$`)
	reModule    = regexp.MustCompile(`^[a-z][a-z0-9-]{1,31}$`)
	reDNSLabel  = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)
	reDNSName   = regexp.MustCompile(`^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$`)
	reKind      = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]{0,62}$`)
	reSnake     = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
	reLabelKey  = regexp.MustCompile(`^([a-z0-9]([-a-z0-9.]*[a-z0-9])?/)?[A-Za-z0-9]([-A-Za-z0-9_.]*[A-Za-z0-9])?$`)
	reLabelVal  = regexp.MustCompile(`^([A-Za-z0-9]([-A-Za-z0-9_.]*[A-Za-z0-9])?)?$`)
	secretValue = []*regexp.Regexp{
		regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`),
		regexp.MustCompile(`(?i)\bbearer\s+[a-z0-9._~+/=-]{16,}`),
		regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
		regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}`),
		// A JWT whose payload does not start with eyJ is still header.payload.signature.
		regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}`),
		regexp.MustCompile(`(?i)(password|passwd|pwd|secret|token|api[_-]?key)\s*[=:]\s*\S{4,}`),
		// GitHub tokens: ghp_, gho_, ghu_, ghs_, ghr_ and fine-grained github_pat_.
		regexp.MustCompile(`gh[pousr]_[A-Za-z0-9]{20,}`),
		regexp.MustCompile(`github_pat_[A-Za-z0-9_]{20,}`),
		// Other common token prefixes: Slack, GitLab, OpenAI-style sk-.
		regexp.MustCompile(`\bxox[abposr]-[A-Za-z0-9-]{10,}`),
		regexp.MustCompile(`\bglpat-[A-Za-z0-9_-]{20,}`),
		regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{20,}`),
		// A URL with user:password@host.
		regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://[^\s/@:]+:[^\s/@]+@`),
		// An Authorization header value with a scheme ("Basic ...", "Digest ...").
		regexp.MustCompile(`(?i)\bauthorization\s*[:=]\s*(basic|bearer|digest|negotiate|token)\s+\S{6,}`),
		regexp.MustCompile(`(?i)\bpwd\s+is\s+\S+`),
	}

	// Key words matched anywhere in the key with separators removed. They are
	// unlikely to be part of a harmless name. The word "secretary" is removed from the
	// key before this match (see secretKey); "secret_santa" is still rejected.
	secretKeySubstrings = []string{
		"password", "passwd", "secret", "credential", "privatekey", "apikey", "authorization",
		"accesskey", "authtoken", "accesstoken", "apitoken", "refreshtoken", "bearertoken",
		"sshkey", "jwt", "creds",
	}
	// Key words matched as a whole snake/kebab/dot/camel segment, so that token_count
	// and tokens_per_second are accepted but api_token and auth are not.
	secretKeySegments = map[string]bool{
		"token": true, "tokens": true, "pwd": true, "auth": true, "cookie": true, "cookies": true,
		"bearer": true, "passphrase": true, "cred": true,
	}
	// A segment after a secret segment that shows the key is a measurement, a status or an
	// identifier of the credential, not the credential itself (token_count, tokens_per_second,
	// auth_failures, token_id, tokens_used, token_budget). token_id and tokenid agree.
	benignAfterSecret = map[string]bool{
		"count": true, "counts": true, "total": true, "limit": true, "max": true, "min": true,
		"per": true, "rate": true, "size": true, "length": true, "len": true, "usage": true,
		"ttl": true, "age": true, "failures": true, "failure": true, "errors": true, "error": true,
		"attempts": true, "status": true, "result": true, "type": true, "method": true,
		"used": true, "budget": true, "in": true, "out": true, "id": true, "expiry": true,
		"expires": true, "expiration": true, "valid": true, "denied": true, "user": true,
	}
	// A word before token or tokens that makes it an LLM usage counter (prompt_tokens,
	// completion_tokens, input_tokens, output_tokens, total_tokens). Only token and tokens
	// use this list, so api_token, auth_token and access_token are still rejected.
	benignBeforeToken = map[string]bool{
		"prompt": true, "completion": true, "input": true, "output": true, "total": true,
		"cached": true, "reasoning": true, "max": true, "num": true,
	}
	// "key" alone is a credential only bare or after one of these words.
	keyPrefixes = map[string]bool{
		"api": true, "private": true, "secret": true, "access": true, "ssh": true, "signing": true,
		"encryption": true, "master": true, "auth": true, "session": true,
	}
)

type collector struct{ v []Violation }

func (c *collector) add(field, code, msg string) {
	c.v = append(c.v, Violation{Field: field, Code: code, Message: msg})
}

// text checks the common rules for a free text value and returns false if it failed.
func (c *collector) text(field, s string, maxLen int) bool {
	switch {
	case len(s) > maxLen:
		c.add(field, CodeTooLong, fmt.Sprintf("longer than %d bytes", maxLen))
	case !utf8.ValidString(s):
		c.add(field, CodeInvalidFormat, "not valid UTF-8")
	case hasControl(s):
		c.add(field, CodeControlChars, "contains control characters")
	default:
		if looksLikeSecret(s) {
			c.add(field, CodePossibleSecret, "looks like a credential; events must not carry secrets")
			return false
		}
		return true
	}
	return false
}

// pattern checks a value that must match a format (these formats also exclude
// control characters and secrets by construction, except secret-like words).
func (c *collector) pattern(field, s string, re *regexp.Regexp, maxLen int, what string) {
	switch {
	case s == "":
		c.add(field, CodeRequired, "required")
	case len(s) > maxLen:
		c.add(field, CodeTooLong, fmt.Sprintf("longer than %d bytes", maxLen))
	case !re.MatchString(s):
		c.add(field, CodeInvalidFormat, "must be "+what)
	}
}

// hasControl reports control and format characters: C0 and C1 controls (including
// U+0085), DEL, line and paragraph separators (U+2028, U+2029) and every Unicode
// format character (category Cf), which covers zero-width characters and the bidi
// controls U+202A to U+202E and U+2066 to U+2069. Text that reaches a log, an operator
// UI or a model must not carry them. The cost is that a zero-width joiner in an emoji
// sequence is rejected too.
func hasControl(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029' {
			return true
		}
	}
	return false
}

// stripFormat removes format characters, so that "pass\u200bword" is screened as "password".
func stripFormat(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, s)
}

// looksLikeSecret screens a value for credentials. Validate runs it on every free text
// value of every event, so it must stay cheap on ordinary text. Each pattern is guarded
// by a literal that any match must contain, found with strings.Contains or IndexByte, and
// the regular expression runs only when the guard passes. Input with U+017F or U+212A
// takes the unguarded path, because (?i) matches them as s and k, which the lower-cased
// guards would miss. No other non-ASCII rune folds to an ASCII letter. Both paths accept
// and reject the same values (see TestSecretGuardsMatchRegexps).
func looksLikeSecret(s string) bool {
	s = stripFormat(s)
	if strings.ContainsAny(s, "\u017f\u212a") {
		return matchSecretPatterns(s)
	}
	return matchSecretGuarded(s)
}

// matchSecretPatterns runs every pattern, without guards.
func matchSecretPatterns(s string) bool {
	for _, re := range secretValue {
		if re.MatchString(s) {
			return true
		}
	}
	return false
}

// Indexes into secretValue. Keep the order in sync with that list.
const (
	spPrivateKey = iota
	spBearer
	spAKIA
	spJWT2
	spJWT3
	spKeyword
	spGitHub
	spGitHubPAT
	spSlack
	spGitLab
	spSK
	spURL
	spAuthorization
	spPwdIs
	spCount
)

func matchSecretGuarded(s string) bool {
	if len(secretValue) != spCount {
		return matchSecretPatterns(s)
	}
	run := func(i int) bool { return secretValue[i].MatchString(s) }
	hasEq := strings.IndexAny(s, "=:") >= 0
	hasUnderscore := strings.IndexByte(s, '_') >= 0
	hasDash := strings.IndexByte(s, '-') >= 0
	hasDot := strings.IndexByte(s, '.') >= 0

	switch {
	case hasDash && strings.Contains(s, "-----BEGIN ") && run(spPrivateKey):
		return true
	case hasDash && strings.Contains(s, "sk-") && run(spSK):
		return true
	case hasDash && strings.Contains(s, "glpat-") && run(spGitLab):
		return true
	case hasDash && strings.Contains(s, "xox") && run(spSlack):
		return true
	case hasDot && strings.Contains(s, "eyJ") && (run(spJWT2) || run(spJWT3)):
		return true
	case strings.Contains(s, "AKIA") && run(spAKIA):
		return true
	case hasUnderscore && strings.Contains(s, "gh") && run(spGitHub):
		return true
	case hasUnderscore && strings.Contains(s, "github_pat_") && run(spGitHubPAT):
		return true
	case strings.Contains(s, "://") && strings.IndexByte(s, '@') >= 0 && run(spURL):
		return true
	}
	// The rest are case-insensitive keyword patterns. "bearer" needs a b, "pwd is" a p,
	// and the others need = or :.
	if !hasEq && !strings.ContainsAny(s, "BbPp") {
		return false
	}
	l := strings.ToLower(s)
	switch {
	case strings.Contains(l, "bearer") && run(spBearer):
		return true
	case hasEq && (strings.Contains(l, "pwd") || strings.Contains(l, "passw") || strings.Contains(l, "secret") ||
		strings.Contains(l, "token") || strings.Contains(l, "api")) && run(spKeyword):
		return true
	case hasEq && strings.Contains(l, "authorization") && run(spAuthorization):
		return true
	case strings.Contains(l, "pwd") && run(spPwdIs):
		return true
	}
	return false
}

// keySegments splits a key on _ - . / and on lower-to-upper camel case boundaries.
func keySegments(k string) []string {
	var segs []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			segs = append(segs, strings.ToLower(string(cur)))
			cur = cur[:0]
		}
	}
	var prev rune
	for _, r := range stripFormat(k) {
		switch {
		case r == '_' || r == '-' || r == '.' || r == '/' || unicode.IsSpace(r):
			flush()
		case unicode.IsUpper(r) && (unicode.IsLower(prev) || unicode.IsDigit(prev)):
			flush()
			cur = append(cur, r)
		default:
			cur = append(cur, r)
		}
		prev = r
	}
	flush()
	return segs
}

// secretKey reports whether a key name suggests a credential. It is a best-effort
// screen. Rules, in order:
//
//   - Reject if the key, with separators removed, contains a strong word (password,
//     secret, credential, apikey, authtoken, sshkey, jwt, creds, and so on). "secretary"
//     is not a credential and is accepted; "secret_santa" is rejected.
//   - Reject if a segment is token, tokens, pwd, auth, cookie, bearer, passphrase or cred,
//     unless the next segment says it is a measurement or status (count, used, budget, id,
//     expiry, ...) or, for token and tokens, the previous one says it is an LLM usage
//     counter (prompt, completion, input, output, total, ...).
//   - Reject "key" when bare or after api, private, secret, access, ssh and similar words.
//
// It matches whole segments for the weak words, to avoid rejecting token_count.
func secretKey(k string) bool {
	segs := keySegments(k)
	joined := strings.Join(segs, "")
	// "secretary" and "secretariat" are ordinary words, not credentials.
	joined = strings.NewReplacer("secretariat", "", "secretary", "", "secretaries", "").Replace(joined)
	for _, w := range secretKeySubstrings {
		if strings.Contains(joined, w) {
			return true
		}
	}
	for i, s := range segs {
		next := ""
		if i+1 < len(segs) {
			next = segs[i+1]
		}
		if secretKeySegments[s] && !benignAfterSecret[next] {
			if (s == "token" || s == "tokens") && i > 0 && benignBeforeToken[segs[i-1]] {
				continue
			}
			return true
		}
		if s == "key" && (len(segs) == 1 || (i > 0 && keyPrefixes[segs[i-1]])) {
			return true
		}
	}
	return false
}

// ValidateWire is Validate plus the rules for an event that arrived from outside the core.
// It also rejects trust_level "internal", which only code inside the core may set on events
// it built. Ingest code must call ApplyIdentity and then CheckWire (or ValidateWire), never
// plain Validate: Validate alone accepts a wire "internal" claim.
func ValidateWire(e Event, opts Options) []Violation {
	vs := Validate(e, opts)
	if e.TrustLevel == TrustInternal {
		vs = append(vs, Violation{Field: "trust_level", Code: CodeUnknownValue, Message: "internal is not allowed for an event received from outside the core"})
	}
	return vs
}

// CheckWire runs ValidateWire and returns a *ValidationError, or nil if the event is acceptable.
func CheckWire(e Event, opts Options) error {
	if v := ValidateWire(e, opts); len(v) > 0 {
		return &ValidationError{Violations: v}
	}
	return nil
}

// Validate checks an event that may come from outside the core. It returns every
// violation found, so a caller can report them all. An empty result means the event
// is acceptable. It does not make the content true; it bounds its size and shape.
func Validate(e Event, opts Options) []Violation {
	var c collector
	now := opts.Now
	if now.IsZero() {
		now = time.Now()
	}
	skew, maxAge := opts.MaxFutureSkew, opts.MaxAge
	if skew <= 0 {
		skew = DefaultMaxFutureSkew
	}
	if maxAge <= 0 {
		maxAge = DefaultMaxAge
	}
	modules := opts.Modules
	if modules == nil {
		modules = DefaultModules
	}

	if e.SchemaVersion != SchemaVersion {
		c.add("schema_version", CodeUnknownValue, fmt.Sprintf("must be %d", SchemaVersion))
	}
	c.pattern("id", e.ID, reUUID, 36, "a lower-case UUID of version 4 or 7")

	switch {
	case e.Time.IsZero():
		c.add("time", CodeRequired, "required")
	case e.Time.UTC().Year() < 1 || e.Time.UTC().Year() > 9999:
		c.add("time", CodeInvalidFormat, "year must be between 0001 and 9999")
	case e.Time.After(now.Add(skew)):
		c.add("time", CodeTimeSkew, fmt.Sprintf("more than %s in the future", skew))
	case e.Time.Before(now.Add(-maxAge)):
		c.add("time", CodeTimeSkew, fmt.Sprintf("older than %s", maxAge))
	}

	c.pattern("type", e.Type, reType, MaxTypeLen, "dotted lower-case words, for example earthworm.heartbeat.missed")

	if e.Severity.Rank() == 0 {
		c.add("severity", CodeUnknownValue, "must be one of informational, low, medium, high, critical")
	}
	switch e.TrustLevel {
	case TrustUnauthenticated, TrustChannelAuthenticated, TrustInternal:
	default:
		c.add("trust_level", CodeUnknownValue, "must be one of unauthenticated, channel_authenticated, internal")
	}

	c.pattern("source.module", e.Source.Module, reModule, 32, "a module name")
	if _, ok := modules[e.Source.Module]; e.Source.Module != "" && reModule.MatchString(e.Source.Module) && !ok {
		c.add("source.module", CodeUnknownValue, "not in the module registry")
	}
	if e.Source.Instance != "" {
		c.pattern("source.instance", e.Source.Instance, reDNSName, MaxNameLen, "a DNS-style name")
	}

	validateSubject(&c, e.Subject)

	if len(e.Evidence) > MaxEvidence {
		c.add("evidence", CodeTooMany, fmt.Sprintf("more than %d items", MaxEvidence))
	}
	for i, ev := range e.Evidence {
		if i >= MaxEvidence {
			break
		}
		f := fmt.Sprintf("evidence[%d]", i)
		c.pattern(f+".kind", ev.Kind, reSnake, 64, "lower snake case")
		if ev.Summary != "" {
			c.text(f+".summary", ev.Summary, MaxSummaryLen)
		}
		if len(ev.Attributes) > MaxAttributes {
			c.add(f+".attributes", CodeTooMany, fmt.Sprintf("more than %d attributes", MaxAttributes))
			continue
		}
		for _, k := range sortedKeys(ev.Attributes) {
			fk := f + ".attributes." + safeName(k)
			c.pattern(fk, k, reSnake, 64, "lower snake case")
			if secretKey(k) {
				c.add(fk, CodePossibleSecret, "key name suggests a credential; events must not carry secrets")
			}
			c.text(fk, ev.Attributes[k], MaxAttributeValueLen)
		}
	}

	if len(e.Labels) > MaxLabels {
		c.add("labels", CodeTooMany, fmt.Sprintf("more than %d labels", MaxLabels))
	} else {
		for _, k := range sortedKeys(e.Labels) {
			fk := "labels." + safeName(k)
			c.pattern(fk, k, reLabelKey, MaxNameLen+64, "a Kubernetes-style label key")
			if secretKey(k) {
				c.add(fk, CodePossibleSecret, "key name suggests a credential; events must not carry secrets")
			}
			v := e.Labels[k]
			switch {
			case len(v) > MaxLabelValueLen:
				c.add(fk, CodeTooLong, fmt.Sprintf("value longer than %d bytes", MaxLabelValueLen))
			case !reLabelVal.MatchString(v):
				c.add(fk, CodeInvalidFormat, "value must be a Kubernetes-style label value")
			case looksLikeSecret(v):
				c.add(fk, CodePossibleSecret, "looks like a credential; events must not carry secrets")
			}
		}
	}

	if n := encodedSize(e); n > MaxEncodedSize {
		c.add("event", CodeTooLarge, fmt.Sprintf("encodes to more than %d bytes", MaxEncodedSize))
	}
	return c.v
}

func validateSubject(c *collector, s Subject) {
	if s.IsZero() {
		c.add("subject", CodeRequired, "at least one subject field is required")
		return
	}
	if s.Namespace != "" {
		c.pattern("subject.namespace", s.Namespace, reDNSLabel, MaxLabelValueLen, "a DNS label")
	}
	if s.Node != "" {
		c.pattern("subject.node", s.Node, reDNSName, MaxNameLen, "a DNS-style name")
	}
	if s.Pod != "" {
		c.pattern("subject.pod", s.Pod, reDNSName, MaxNameLen, "a DNS-style name")
		if s.Namespace == "" {
			c.add("subject.namespace", CodeRequired, "required when pod is set")
		}
	}
	if (s.ResourceKind == "") != (s.ResourceName == "") {
		c.add("subject.resource_kind", CodeRequired, "resource_kind and resource_name must be set together")
	}
	if s.ResourceKind != "" {
		c.pattern("subject.resource_kind", s.ResourceKind, reKind, 63, "a Kubernetes kind such as Pod or Deployment")
	}
	if s.ResourceName != "" {
		c.pattern("subject.resource_name", s.ResourceName, reDNSName, MaxNameLen, "a DNS-style name")
	}
}

var reSafeName = regexp.MustCompile(`^[A-Za-z0-9_./-]{1,64}$`)

// safeName makes an untrusted map key safe to put in a field path in an error. Keys
// that are not plain identifiers, or that look like a credential, are not echoed.
func safeName(k string) string {
	if reSafeName.MatchString(k) && !looksLikeSecret(k) {
		return k
	}
	return "<invalid key>"
}

func sortedKeys(m map[string]string) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

// encodedSize is the size of the protobuf encoding. It returns 0 when a count limit is
// already exceeded, because Validate reports that and the event is rejected anyway.
func encodedSize(e Event) int {
	if len(e.Evidence) > MaxEvidence || len(e.Labels) > MaxLabels {
		return 0
	}
	for _, ev := range e.Evidence {
		if len(ev.Attributes) > MaxAttributes {
			return 0
		}
	}
	return proto.Size(ToProto(e))
}
