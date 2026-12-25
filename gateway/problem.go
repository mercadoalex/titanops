package gateway

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
)

// Problem codes. They are part of the /v1 contract (api/openapi/titanops-v1.yaml,
// components.schemas.Problem.code). Adding a code is additive. Never repurpose one.
const (
	CodeUnauthenticated   = "unauthenticated"
	CodeInsufficientScope = "insufficient_scope"
	CodeValidationFailed  = "validation_failed"
	CodeInvalidID         = "invalid_id"
	CodeMalformedBody     = "malformed_body"
	CodeUnknownField      = "unknown_field"
	CodeNotFound          = "not_found"
	CodeMethodNotAllowed  = "method_not_allowed"
	CodeBodyTooLarge      = "body_too_large"
	CodeURITooLong        = "uri_too_long"
	CodeUnsupportedMedia  = "unsupported_media_type"
	CodeRateLimited       = "rate_limited"
	CodeInternalError     = "internal_error"
	CodeNotReady          = "not_ready"
	CodeAuthNotConfigured = "auth_not_configured"
	CodeNotImplemented    = "not_implemented"
	// Added in 4b-2.
	CodeInvalidCursor         = "invalid_cursor"
	CodePaginationUnavailable = "pagination_unavailable"
	CodeStateConflict         = "state_conflict"
	CodeIdempotencyKeyReuse   = "idempotency_key_reuse"
	CodePreconditionFailed    = "precondition_failed"
	CodePreconditionRequired  = "precondition_required"
	// Added in F2.4c.
	CodeGone           = "gone"
	problemTypePrefix  = "urn:titanops:problem:"
	problemContentType = "application/problem+json"
	requestIDHeader    = "X-Request-Id"
)

// problemTitles holds the fixed English title of each code. Clients match on code, not title.
var problemTitles = map[string]string{
	CodeUnauthenticated:   "Authentication required",
	CodeInsufficientScope: "Insufficient scope",
	CodeValidationFailed:  "Request validation failed",
	CodeInvalidID:         "Invalid identifier",
	CodeMalformedBody:     "Malformed request body",
	CodeUnknownField:      "Unknown field in request body",
	CodeNotFound:          "Not found",
	CodeMethodNotAllowed:  "Method not allowed",
	CodeBodyTooLarge:      "Request body too large",
	CodeURITooLong:        "Request URI too long",
	CodeUnsupportedMedia:  "Unsupported media type",
	CodeRateLimited:       "Too many requests",
	CodeInternalError:     "Internal error",
	CodeNotReady:          "Not ready",
	CodeAuthNotConfigured: "Authentication is not configured",
	CodeNotImplemented:    "Not implemented",

	CodeInvalidCursor:         "Invalid cursor",
	CodePaginationUnavailable: "Pagination is not available",
	CodeStateConflict:         "State conflict",
	CodeIdempotencyKeyReuse:   "Idempotency key reuse",
	CodePreconditionFailed:    "Precondition failed",
	CodePreconditionRequired:  "Precondition required",
	CodeGone:                  "Gone",
}

// FieldError is one entry of Problem.Errors.
type FieldError struct {
	Field  string `json:"field"`
	Code   string `json:"code"`
	Detail string `json:"detail,omitempty"`
}

// Problem is an RFC 9457 problem details object with the TitanOps members.
type Problem struct {
	Type          string       `json:"type"`
	Title         string       `json:"title"`
	Status        int          `json:"status"`
	Code          string       `json:"code"`
	Detail        string       `json:"detail,omitempty"`
	Instance      string       `json:"instance,omitempty"`
	RequestID     string       `json:"request_id,omitempty"`
	RequiredScope string       `json:"required_scope,omitempty"`
	Errors        []FieldError `json:"errors,omitempty"`
}

// problemType returns the stable URN for a code: urn:titanops:problem:<code with dashes>.
func problemType(code string) string {
	return problemTypePrefix + strings.ReplaceAll(code, "_", "-")
}

// writeProblem writes an application/problem+json response. The detail must be fixed
// text written by the gateway. It never holds a caller-supplied value, an internal
// error string, a path or a secret.
func writeProblem(w http.ResponseWriter, r *http.Request, status int, code, detail string, opts ...func(*Problem)) {
	p := Problem{
		Type:      problemType(code),
		Title:     problemTitles[code],
		Status:    status,
		Code:      code,
		Detail:    detail,
		Instance:  safeInstance(r.URL.Path),
		RequestID: w.Header().Get(requestIDHeader),
	}
	for _, o := range opts {
		o(&p)
	}
	h := w.Header()
	h.Set("Content-Type", problemContentType)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(p)
}

// safeInstanceRe is the shape of a path that is echoed in "instance".
var safeInstanceRe = regexp.MustCompile(`^[A-Za-z0-9/._~-]{1,256}$`)

// safeInstance returns the request path for the "instance" member, or "" when the path is
// longer than 256 bytes or holds anything but unreserved URL characters. A path is
// attacker-controlled text that a UI or a model may read later, so free text never goes in.
func safeInstance(path string) string {
	if safeInstanceRe.MatchString(path) {
		return path
	}
	return ""
}

func withScope(scope string) func(*Problem) {
	return func(p *Problem) { p.RequiredScope = scope }
}

func withFieldErrors(errs []FieldError) func(*Problem) {
	return func(p *Problem) { p.Errors = errs }
}
