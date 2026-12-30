// Package sanitize neutralizes text that comes from a monitored system before an LLM reads
// it. Event narratives, labels, pod names and certificate fields can carry attacker text:
// invisible characters that hide instructions, bidi controls that reorder what a human
// reviewer sees, control characters, and very long strings.
//
// Sanitizing does not make the text safe to obey. The server also wraps every result in an
// envelope that names these fields as untrusted data. This package removes the tricks that
// defeat a human or tool that inspects the text, and bounds its size.
package sanitize

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Per-field caps in runes.
const (
	MaxID        = 128
	MaxLabel     = 256
	MaxNarrative = 2048
	// MaxItems is the most elements kept from an array or map.
	MaxItems = 50
)

// Marker ends a string that was cut. It counts toward the bound.
const Marker = "...[truncated]"

var markerRunes = utf8.RuneCountInString(Marker)

// bidi controls, zero-width and invisible formatting characters, and line separators.
// Most are category Cf, which is already refused below. They are listed so that a change
// in the Unicode tables of the Go version cannot reopen them.
var forbiddenTable = &unicode.RangeTable{
	R16: []unicode.Range16{
		{Lo: 0x00AD, Hi: 0x00AD, Stride: 1}, // soft hyphen
		{Lo: 0x034F, Hi: 0x034F, Stride: 1}, // combining grapheme joiner
		{Lo: 0x061C, Hi: 0x061C, Stride: 1}, // Arabic letter mark
		{Lo: 0x115F, Hi: 0x1160, Stride: 1}, // Hangul choseong and jungseong fillers
		{Lo: 0x17B4, Hi: 0x17B5, Stride: 1}, // Khmer inherent vowels
		{Lo: 0x180B, Hi: 0x180E, Stride: 1}, // Mongolian free variation selectors, vowel separator
		{Lo: 0x200B, Hi: 0x200F, Stride: 1}, // zero-width space, joiners, LRM, RLM
		{Lo: 0x2028, Hi: 0x202E, Stride: 1}, // line and paragraph separators, bidi embeddings
		{Lo: 0x2060, Hi: 0x206F, Stride: 1}, // word joiner, invisible operators, bidi isolates, deprecated formats
		{Lo: 0x2800, Hi: 0x2800, Stride: 1}, // braille pattern blank
		{Lo: 0x3164, Hi: 0x3164, Stride: 1}, // Hangul filler
		{Lo: 0xFE00, Hi: 0xFE0F, Stride: 1}, // variation selectors
		{Lo: 0xFEFF, Hi: 0xFEFF, Stride: 1}, // byte order mark, zero-width no-break space
		{Lo: 0xFFA0, Hi: 0xFFA0, Stride: 1}, // halfwidth Hangul filler
		{Lo: 0xFFF9, Hi: 0xFFFB, Stride: 1}, // interlinear annotation
	},
	R32: []unicode.Range32{
		{Lo: 0xE0000, Hi: 0xE007F, Stride: 1}, // tag characters (hidden instruction smuggling)
		{Lo: 0xE0100, Hi: 0xE01EF, Stride: 1}, // variation selectors supplement
	},
}

// Forbidden reports whether r is dropped from text: control and format characters, bidi
// controls, invisible characters, tag characters, private use, surrogates, unassigned
// code points and the replacement character.
func Forbidden(r rune) bool {
	if r == utf8.RuneError {
		return true
	}
	if unicode.Is(forbiddenTable, r) {
		return true
	}
	if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Co, r) || unicode.Is(unicode.Cs, r) {
		return true
	}
	if unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) {
		return true
	}
	// Anything that is not a graphic character or a space is unassigned or unprintable.
	return !unicode.IsGraphic(r)
}

// Text returns s with forbidden runes and invalid UTF-8 replaced by a space, runs of white
// space collapsed to one space, the ends trimmed, and the result cut to maxRunes runes
// (Marker included). The function is idempotent. A maxRunes of 0 or less gives "".
func Text(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	var b strings.Builder
	n := 0
	pendingSpace := false
	truncated := false
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		i += size
		if (r == utf8.RuneError && size <= 1) || Forbidden(r) || unicode.IsSpace(r) {
			pendingSpace = true
			continue
		}
		add := 1
		if pendingSpace && n > 0 {
			add = 2
		}
		if n+add > maxRunes {
			truncated = true
			break
		}
		if add == 2 {
			b.WriteByte(' ')
		}
		pendingSpace = false
		b.WriteRune(r)
		n += add
	}
	if !truncated {
		return b.String()
	}
	// Make room for the marker, cutting whole runes, then trim a trailing space.
	out := []rune(b.String())
	keep := maxRunes - markerRunes
	if keep < 0 {
		return string([]rune(Marker)[:maxRunes])
	}
	if len(out) > keep {
		out = out[:keep]
	}
	return strings.TrimRight(string(out), " ") + Marker
}

// Strings sanitizes at most MaxItems elements of in, each cut to maxRunes. It reports
// whether elements were dropped. The result is never nil, so it encodes as [].
func Strings(in []string, maxRunes int) (out []string, dropped bool) {
	n := min(len(in), MaxItems)
	out = make([]string, n)
	for i := 0; i < n; i++ {
		out[i] = Text(in[i], maxRunes)
	}
	return out, len(in) > n
}

// Redactor replaces secrets in output strings with [redacted]. It is a last line of
// defense: the token is never put into any result in the first place.
type Redactor struct{ secrets []string }

// NewRedactor builds a redactor for the given secrets and, for each, the hex SHA-256 of
// the secret (the form the gateway token configuration stores). Empty values are ignored.
func NewRedactor(secrets ...string) *Redactor {
	r := &Redactor{}
	for _, s := range secrets {
		if s == "" {
			continue
		}
		sum := sha256.Sum256([]byte(s))
		r.secrets = append(r.secrets, s, hex.EncodeToString(sum[:]))
	}
	return r
}

// Apply replaces every occurrence of a secret in s.
func (r *Redactor) Apply(s string) string {
	if r == nil {
		return s
	}
	for _, sec := range r.secrets {
		if strings.Contains(s, sec) {
			s = strings.ReplaceAll(s, sec, "[redacted]")
		}
	}
	return s
}

// ApplyBytes is Apply for a byte slice.
func (r *Redactor) ApplyBytes(b []byte) []byte {
	if r == nil {
		return b
	}
	return []byte(r.Apply(string(b)))
}

// Field redacts, sanitizes and redacts again. The second pass catches a secret that was
// split by characters the sanitizer removes. The first one keeps the cut of a long string
// from leaving half of a secret.
func (r *Redactor) Field(s string, maxRunes int) string {
	return r.Apply(Text(r.Apply(s), maxRunes))
}
