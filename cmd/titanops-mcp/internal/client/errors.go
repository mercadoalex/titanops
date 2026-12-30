package client

import (
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/mercadoalex/titanops/cmd/titanops-mcp/internal/sanitize"
)

// Kind classifies a failure for the model. The set is closed: the server maps each kind to
// a fixed message and never forwards text written by the gateway.
type Kind string

// The failure kinds.
const (
	KindUnauthenticated  Kind = "unauthenticated"
	KindForbidden        Kind = "forbidden"
	KindNotFound         Kind = "not_found"
	KindRateLimited      Kind = "rate_limited"
	KindUnavailable      Kind = "unavailable"
	KindNotAvailableYet  Kind = "not_available_yet"
	KindInvalidArgument  Kind = "invalid_argument"
	KindUpstreamError    Kind = "upstream_error"
	KindTimeout          Kind = "timeout"
	KindResponseTooLarge Kind = "response_too_large"
)

// ErrResponseTooLarge is wrapped by the error of a response above the byte cap.
var ErrResponseTooLarge = errors.New("response too large")

// APIError is every failure of a client call. Status is 0 when no response was read.
// Title is the gateway's text, untrusted and cut. It is kept for diagnosis and never
// reaches the model. Error() leaves it out.
type APIError struct {
	Kind          Kind
	Status        int
	Code          string // problem code, only when it matches ^[a-z_]{1,64}$
	Title         string
	RequestID     string        // only when it is a UUID
	RetryAfter    time.Duration // Retry-After header, 0 when absent
	ResetAfter    time.Duration // RateLimit-Reset on a 429, report only, never a retry trigger
	RequiredScope string        // only when it looks like a scope
	Err           error
}

func (e *APIError) Error() string {
	s := fmt.Sprintf("titanops api: %s", e.Kind)
	if e.Status != 0 {
		s += fmt.Sprintf(" (status %d", e.Status)
		if e.Code != "" {
			s += ", code " + e.Code
		}
		s += ")"
	}
	return s
}

// Unwrap returns the cause, for errors.Is(err, context.DeadlineExceeded) and the like.
func (e *APIError) Unwrap() error { return e.Err }

var (
	codeRe  = regexp.MustCompile(`^[a-z_]{1,64}$`)
	uuidRe  = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	scopeRe = regexp.MustCompile(`^[a-z_]{1,32}:[a-z_]{1,32}$`)
)

func invalidArg(format string, args ...any) *APIError {
	return &APIError{Kind: KindInvalidArgument, Err: fmt.Errorf(format, args...)}
}

// kindForStatus maps an HTTP status to a kind.
func kindForStatus(status int) Kind {
	switch {
	case status == 400 || status == 422:
		return KindInvalidArgument
	case status == 401:
		return KindUnauthenticated
	case status == 403:
		return KindForbidden
	case status == 404:
		return KindNotFound
	case status == 429:
		return KindRateLimited
	case status == 501:
		return KindNotAvailableYet
	case status == 503:
		return KindUnavailable
	default:
		return KindUpstreamError
	}
}

// problem is the part of application/problem+json the client reads.
type problem struct {
	Code          string `json:"code"`
	Title         string `json:"title"`
	RequestID     string `json:"request_id"`
	RequiredScope string `json:"required_scope"`
}

func (p problem) apply(e *APIError) {
	if codeRe.MatchString(p.Code) {
		e.Code = p.Code
	}
	if uuidRe.MatchString(p.RequestID) {
		e.RequestID = p.RequestID
	}
	if scopeRe.MatchString(p.RequiredScope) {
		e.RequiredScope = p.RequiredScope
	}
	e.Title = sanitize.Text(p.Title, 200)
}
