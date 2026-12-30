package config

import (
	"fmt"
	"log/slog"
)

// redacted is what every formatting path prints in place of a secret.
const redacted = "[redacted]"

// Secret holds a credential. Every way of printing it (fmt verbs, slog, JSON, text)
// yields "[redacted]". The only way to read the value is Reveal, which the HTTP client
// calls once to build the Authorization header.
type Secret struct{ v string }

// NewSecret wraps a credential.
func NewSecret(v string) Secret { return Secret{v: v} }

// Reveal returns the credential. Do not log or return the result.
func (s Secret) Reveal() string { return s.v }

// IsSet reports whether the secret is non-empty.
func (s Secret) IsSet() bool { return s.v != "" }

// String implements fmt.Stringer.
func (Secret) String() string { return redacted }

// GoString implements fmt.GoStringer (the %#v verb).
func (Secret) GoString() string { return redacted }

// Format implements fmt.Formatter, so no verb can reach the field.
func (Secret) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte(redacted)) }

// LogValue implements slog.LogValuer.
func (Secret) LogValue() slog.Value { return slog.StringValue(redacted) }

// MarshalJSON implements json.Marshaler.
func (Secret) MarshalJSON() ([]byte, error) { return []byte(`"` + redacted + `"`), nil }

// MarshalText implements encoding.TextMarshaler.
func (Secret) MarshalText() ([]byte, error) { return []byte(redacted), nil }
