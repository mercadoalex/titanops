package events

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// Limits. They bound the memory and the log volume one event can cause, and the
// text that can later reach a human reader or a model. Changing a limit is a
// schema decision: record it in docs/decisions.md.
const (
	MaxEncodedSize       = 64 * 1024 // bytes, for any encoded form and for the summed string fields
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
	secretKeys  = []string{"password", "passwd", "secret", "token", "apikey", "authorization", "credential", "privatekey", "cookie", "bearer"}
	secretValue = []*regexp.Regexp{
		regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`),
		regexp.MustCompile(`(?i)\bbearer\s+[a-z0-9._~+/=-]{16,}`),
		regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
		regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}`),
		regexp.MustCompile(`(?i)(password|passwd|secret|token|api[_-]?key)\s*[=:]\s*\S{4,}`),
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

func hasControl(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func looksLikeSecret(s string) bool {
	for _, re := range secretValue {
		if re.MatchString(s) {
			return true
		}
	}
	return false
}

func secretKey(k string) bool {
	n := strings.NewReplacer("_", "", "-", "", ".", "", "/", "").Replace(strings.ToLower(k))
	for _, w := range secretKeys {
		if strings.Contains(n, w) {
			return true
		}
	}
	return false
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

	if n := approxSize(e); n > MaxEncodedSize {
		c.add("event", CodeTooLarge, fmt.Sprintf("fields add up to more than %d bytes", MaxEncodedSize))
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
// that are not plain identifiers are not echoed.
func safeName(k string) string {
	if reSafeName.MatchString(k) {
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

func approxSize(e Event) int {
	n := len(e.ID) + len(e.Type) + len(e.Source.Module) + len(e.Source.Instance) +
		len(e.Subject.Namespace) + len(e.Subject.Node) + len(e.Subject.Pod) +
		len(e.Subject.ResourceKind) + len(e.Subject.ResourceName)
	for _, ev := range e.Evidence {
		n += len(ev.Kind) + len(ev.Summary)
		for k, v := range ev.Attributes {
			n += len(k) + len(v)
		}
	}
	for k, v := range e.Labels {
		n += len(k) + len(v)
	}
	return n
}
