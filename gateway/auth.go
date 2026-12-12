package gateway

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
)

// Role is the permission level of an authenticated caller.
type Role string

const (
	// RoleViewer may read data (GET).
	RoleViewer Role = "viewer"
	// RoleOperator may also change state: approve, reject, pause and resume.
	RoleOperator Role = "operator"
)

// rank orders roles so a higher role satisfies a lower requirement.
func (r Role) rank() int {
	switch r {
	case RoleViewer:
		return 1
	case RoleOperator:
		return 2
	default:
		return 0
	}
}

// Identity is a verified caller.
type Identity struct {
	// ID is the operator name recorded in the audit trail. It comes from the token
	// configuration, never from the request.
	ID   string
	Role Role
}

type ctxKey struct{}

// IdentityFrom returns the identity that the authentication middleware attached to ctx.
func IdentityFrom(ctx context.Context) (Identity, bool) {
	id, ok := ctx.Value(ctxKey{}).(Identity)
	return id, ok
}

// TokenEntry is one credential in the token configuration.
//
// The token itself is never stored: SHA256 is the hex SHA-256 of the token. Generate
// a token with `openssl rand -hex 32` and hash it with `printf %s "$TOKEN" | sha256sum`.
type TokenEntry struct {
	ID     string `json:"id"`
	Role   Role   `json:"role"`
	SHA256 string `json:"sha256"`
}

var (
	idRe     = regexp.MustCompile(`^[A-Za-z0-9._@-]{1,64}$`)
	sha256Re = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

type credential struct {
	identity Identity
	hash     [sha256.Size]byte
}

// Authenticator verifies bearer tokens.
type Authenticator struct {
	creds    []credential
	disabled bool
	rl       *rateLimiter
}

// Environment variables read by AuthenticatorFromEnv.
const (
	// EnvTokensFile is the path of a JSON file holding the token entries. Prefer this:
	// mount it from a Kubernetes Secret.
	EnvTokensFile = "TITANOPS_GATEWAY_TOKENS_FILE"
	// EnvTokens holds the token entries as JSON. Use only when a file is impractical.
	EnvTokens = "TITANOPS_GATEWAY_TOKENS"
	// EnvAuth set to "disabled" turns authentication off. It is only accepted for a
	// loopback listen address (see AllowDisabledFor) and logs a warning.
	EnvAuth = "TITANOPS_GATEWAY_AUTH"
)

// NewAuthenticator builds an Authenticator from token entries. It rejects invalid
// entries and duplicate IDs, and requires at least one entry.
func NewAuthenticator(entries []TokenEntry) (*Authenticator, error) {
	if len(entries) == 0 {
		return nil, errors.New("no tokens configured")
	}
	if err := checkRoleScopes(RoleViewer, RoleOperator); err != nil {
		return nil, err
	}
	a := &Authenticator{}
	seen := make(map[string]bool)
	for i, e := range entries {
		if !idRe.MatchString(e.ID) {
			return nil, fmt.Errorf("token entry %d: id must match %s", i, idRe)
		}
		if seen[e.ID] {
			return nil, fmt.Errorf("token entry %d: duplicate id %q", i, e.ID)
		}
		seen[e.ID] = true
		if e.Role.rank() == 0 {
			return nil, fmt.Errorf("token entry %q: role must be %q or %q", e.ID, RoleViewer, RoleOperator)
		}
		if !sha256Re.MatchString(e.SHA256) {
			return nil, fmt.Errorf("token entry %q: sha256 must be 64 lowercase hex characters", e.ID)
		}
		raw, err := hex.DecodeString(e.SHA256)
		if err != nil {
			return nil, fmt.Errorf("token entry %q: %w", e.ID, err)
		}
		var h [sha256.Size]byte
		copy(h[:], raw)
		a.creds = append(a.creds, credential{identity: Identity{ID: e.ID, Role: e.Role}, hash: h})
	}
	return a, nil
}

// DisabledAuthenticator returns an Authenticator that accepts every request as an
// operator named "anonymous-dev". Use it only for local development.
func DisabledAuthenticator() *Authenticator {
	return &Authenticator{disabled: true}
}

// IsDisabled reports whether authentication is turned off.
func (a *Authenticator) IsDisabled() bool { return a != nil && a.disabled }

// Count returns the number of configured identities.
func (a *Authenticator) Count() int {
	if a == nil {
		return 0
	}
	return len(a.creds)
}

// AuthenticatorFromEnv reads the token configuration from the environment.
// It returns an error when authentication is neither configured nor explicitly disabled.
func AuthenticatorFromEnv(getenv func(string) string, readFile func(string) ([]byte, error)) (*Authenticator, error) {
	if strings.EqualFold(strings.TrimSpace(getenv(EnvAuth)), "disabled") {
		return DisabledAuthenticator(), nil
	}

	var raw []byte
	switch {
	case getenv(EnvTokensFile) != "":
		b, err := readFile(getenv(EnvTokensFile))
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", EnvTokensFile, err)
		}
		raw = b
	case getenv(EnvTokens) != "":
		raw = []byte(getenv(EnvTokens))
	default:
		return nil, fmt.Errorf("gateway authentication is not configured: set %s (preferred) or %s, or set %s=disabled for loopback development",
			EnvTokensFile, EnvTokens, EnvAuth)
	}

	var entries []TokenEntry
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, fmt.Errorf("parsing gateway tokens: %w", err)
	}
	return NewAuthenticator(entries)
}

// OSAuthenticatorFromEnv is AuthenticatorFromEnv using the real environment and file system.
func OSAuthenticatorFromEnv() (*Authenticator, error) {
	return AuthenticatorFromEnv(os.Getenv, os.ReadFile)
}

// AllowDisabledFor returns an error unless addr listens only on a loopback address.
// Authentication may be disabled only when nothing outside the machine can reach the gateway.
func AllowDisabledFor(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("cannot parse listen address %q: %w", addr, err)
	}
	if host == "localhost" {
		return nil
	}
	ip := net.ParseIP(host)
	if ip != nil && ip.IsLoopback() {
		return nil
	}
	return fmt.Errorf("%s=disabled is only allowed on a loopback address (for example 127.0.0.1:8080); the listen address is %q", EnvAuth, addr)
}

// authenticate returns the identity for the request's bearer token.
func (a *Authenticator) authenticate(r *http.Request) (Identity, bool) {
	if a == nil {
		return Identity{}, false
	}
	if a.disabled {
		return Identity{ID: "anonymous-dev", Role: RoleOperator}, true
	}
	header := r.Header.Get("Authorization")
	const prefix = "Bearer "
	if len(header) <= len(prefix) || !strings.EqualFold(header[:len(prefix)], prefix) {
		return Identity{}, false
	}
	token := strings.TrimSpace(header[len(prefix):])
	if token == "" {
		return Identity{}, false
	}
	sum := sha256.Sum256([]byte(token))

	// Compare against every credential so timing does not reveal which one matched.
	var match *credential
	for i := range a.creds {
		if subtle.ConstantTimeCompare(sum[:], a.creds[i].hash[:]) == 1 {
			match = &a.creds[i]
		}
	}
	if match == nil {
		return Identity{}, false
	}
	return match.identity, true
}

// Require wraps next so that it runs only for a caller whose role is at least min.
// A missing or invalid token gets 401; a valid token with too low a role gets 403.
// With no Authenticator the handler fails closed with 503. Errors are plain text:
// this is the legacy /api/* behavior. /v1 routes use requireScope.
func (a *Authenticator) Require(min Role, next http.Handler) http.Handler {
	return a.guard(min, "", false, nil, next)
}

// requireScope wraps next so that it runs only for a caller whose role holds scope.
// Errors are application/problem+json. A 403 names the missing scope.
func (a *Authenticator) requireScope(scope string, next http.Handler) http.Handler {
	return a.guard("", scope, true, nil, next)
}

// requireScopeAudited is requireScope for a write route: when an authenticated caller is
// denied for lack of scope, denied runs (it records the audit entry). It never runs for
// an unauthenticated or rate limited caller, so anonymous traffic cannot fill the audit trail.
func (a *Authenticator) requireScopeAudited(scope string, denied func(http.ResponseWriter, *http.Request, Identity), next http.Handler) http.Handler {
	return a.guard("", scope, true, denied, next)
}

// guard is the single authentication, rate limit and authorization flow behind Require
// and requireScope. min is a role floor ("" for none). scope is a required scope ("" for
// none). problem selects the /v1 error format. denied, when set, is called on a 403 for a
// missing scope.
func (a *Authenticator) guard(min Role, scope string, problem bool, denied func(http.ResponseWriter, *http.Request, Identity), next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setSecurityHeaders(w)
		if a == nil {
			if problem {
				writeProblem(w, r, http.StatusServiceUnavailable, CodeAuthNotConfigured, "The gateway has no authentication configured.")
				return
			}
			http.Error(w, "authentication is not configured", http.StatusServiceUnavailable)
			return
		}
		tooManyFn := func(wait time.Duration) {
			if problem {
				setRetryAfter(w, wait)
				writeProblem(w, r, http.StatusTooManyRequests, CodeRateLimited, "Too many requests. Retry after the time in the Retry-After header.")
				return
			}
			tooMany(w, wait)
		}
		ip := a.rl.clientIP(r)
		if a.rl != nil {
			// Block callers that keep failing before looking at their token at all.
			if ok, wait := a.rl.fail.peek(ip); !ok {
				log.Printf("auth: rate limited ip=%s reason=too_many_failed_auth path=%q", ip, r.URL.Path)
				tooManyFn(wait)
				return
			}
			if ok, wait := a.rl.ip.take(ip); !ok {
				log.Printf("auth: rate limited ip=%s reason=ip_rate path=%q", ip, r.URL.Path)
				tooManyFn(wait)
				return
			}
		}
		id, ok := a.authenticate(r)
		if !ok {
			if a.rl != nil {
				a.rl.fail.take(ip)
			}
			// Never log the token. The identity is unverified: it is only what the
			// caller says it is, via X-Titanops-Identity, and is sanitised.
			log.Printf("auth: failed ip=%s claimed_identity=%s status=401 method=%s path=%q",
				ip, claimedIdentity(r), r.Method, r.URL.Path)
			w.Header().Set("WWW-Authenticate", `Bearer realm="titanops"`)
			if problem {
				writeProblem(w, r, http.StatusUnauthorized, CodeUnauthenticated, "A valid bearer token is required.")
				return
			}
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}
		if a.rl != nil {
			ok, wait, q := a.rl.identity.takeInfo(id.ID)
			if problem {
				setRateLimitHeaders(w, q)
			}
			if !ok {
				log.Printf("auth: rate limited ip=%s identity=%s reason=identity_rate path=%q", ip, id.ID, r.URL.Path)
				tooManyFn(wait)
				return
			}
		}
		if id.Role.rank() < min.rank() {
			log.Printf("auth: forbidden ip=%s identity=%s status=403 role=%s required=%s method=%s path=%q",
				ip, id.ID, id.Role, min, r.Method, r.URL.Path)
			http.Error(w, "forbidden: requires role "+string(min), http.StatusForbidden)
			return
		}
		if scope != "" && !id.Role.HasScope(scope) {
			log.Printf("auth: forbidden ip=%s identity=%s status=403 role=%s required_scope=%s method=%s path=%q",
				ip, id.ID, id.Role, scope, r.Method, r.URL.Path)
			if denied != nil {
				denied(w, r, id)
			}
			writeProblem(w, r, http.StatusForbidden, CodeInsufficientScope,
				"The token does not hold the scope this route requires.", withScope(scope))
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, id)))
	})
}

// RequireFunc is Require for a handler function.
func (a *Authenticator) RequireFunc(min Role, next http.HandlerFunc) http.Handler {
	return a.Require(min, next)
}

// setSecurityHeaders applies headers appropriate for an API that returns operational data.
func setSecurityHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
	h.Set("Referrer-Policy", "no-referrer")
}

// claimedIdentity returns the unverified identity a caller names in X-Titanops-Identity,
// or "unknown" when absent or not a valid identity string (which also blocks log injection).
func claimedIdentity(r *http.Request) string {
	if v := r.Header.Get("X-Titanops-Identity"); idRe.MatchString(v) {
		return v
	}
	return "unknown"
}
