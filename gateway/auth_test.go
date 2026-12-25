package gateway

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func hashOf(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func do(mux http.Handler, method, path string, body []byte, header http.Header) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	for k, v := range header {
		req.Header[k] = v
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func bearer(token string) http.Header {
	return http.Header{"Authorization": []string{"Bearer " + token}}
}

// --- every route is protected ---

var allRoutes = []struct{ method, path string }{
	{http.MethodGet, "/api/health"},
	{http.MethodGet, "/api/actions"},
	{http.MethodGet, "/api/correlations"},
	{http.MethodPost, "/api/overrides"},
	{http.MethodGet, "/api/audit"},
	{http.MethodGet, "/api/explain/act-1"},
	{http.MethodGet, "/api/ollinai"},
}

func TestEveryRouteRejectsMissingOrWrongCredentials(t *testing.T) {
	_, mux := setupTestGateway(t)
	cases := map[string]http.Header{
		"no header":      nil,
		"wrong token":    bearer("not-a-real-token"),
		"empty token":    {"Authorization": []string{"Bearer "}},
		"basic scheme":   {"Authorization": []string{"Basic dXNlcjpwYXNz"}},
		"token only":     {"Authorization": []string{"tok-viewer-vic"}},
		"query-string":   nil, // tokens in URLs must not work
		"hash as token":  bearer(hashOf("tok-viewer-vic")),
		"prefix of real": bearer("tok-viewer-v"),
	}
	for _, rt := range allRoutes {
		for name, h := range cases {
			path := rt.path
			if name == "query-string" {
				path += "?token=tok-viewer-vic&access_token=tok-viewer-vic"
			}
			rec := do(mux, rt.method, path, []byte(`{}`), h)
			if rec.Code != http.StatusUnauthorized {
				t.Errorf("%s %s with %s: status %d, want 401", rt.method, rt.path, name, rec.Code)
			}
			if rec.Header().Get("WWW-Authenticate") == "" {
				t.Errorf("%s %s with %s: missing WWW-Authenticate", rt.method, rt.path, name)
			}
		}
	}
}

func TestGatewayWithoutAuthenticatorFailsClosed(t *testing.T) {
	gw := NewGateway() // SetAuthenticator never called
	mux := http.NewServeMux()
	gw.RegisterRoutes(mux)
	for _, rt := range allRoutes {
		rec := do(mux, rt.method, rt.path, []byte(`{}`), bearer("tok-viewer-vic"))
		if rec.Code != http.StatusServiceUnavailable {
			t.Errorf("%s %s: status %d, want 503 when authentication is not configured", rt.method, rt.path, rec.Code)
		}
	}
}

// --- roles ---

func TestViewerCanReadButNotOverride(t *testing.T) {
	_, mux := setupTestGateway(t)
	for _, rt := range allRoutes {
		rec := do(mux, rt.method, rt.path, []byte(`{"operation":"pause","module_id":"earthworm"}`), bearer("tok-viewer-vic"))
		if rt.path == "/api/overrides" {
			if rec.Code != http.StatusForbidden {
				t.Errorf("viewer on overrides: status %d, want 403", rec.Code)
			}
			continue
		}
		if rec.Code == http.StatusUnauthorized || rec.Code == http.StatusForbidden {
			t.Errorf("viewer on %s %s: status %d, should be allowed", rt.method, rt.path, rec.Code)
		}
	}
}

func TestViewerOverrideChangesNothingAndLeavesNoAuditEntry(t *testing.T) {
	gw, mux := setupTestGateway(t)
	before := len(gw.Audit().Query(context.Background(), AuditFilter{}))
	rec := do(mux, http.MethodPost, "/api/overrides", []byte(`{"operation":"pause","module_id":"earthworm"}`), bearer("tok-viewer-vic"))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status %d, want 403", rec.Code)
	}
	if after := len(gw.Audit().Query(context.Background(), AuditFilter{})); after != before {
		t.Fatalf("a forbidden override wrote %d audit entries", after-before)
	}
}

func TestOperatorCanOverrideAndAuditUsesTheTokenIdentity(t *testing.T) {
	gw, mux := setupTestGateway(t)
	rec := do(mux, http.MethodPost, "/api/overrides", []byte(`{"operation":"pause","module_id":"earthworm"}`), bearer("tok-operator-bob"))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	var got []AuditEntry
	for _, e := range gw.Audit().Query(context.Background(), AuditFilter{}) {
		if e.ActionType == "pause" {
			got = append(got, e)
		}
	}
	if len(got) != 1 || got[0].OperatorID != "operator-bob" {
		t.Fatalf("audit = %+v, want one pause entry by operator-bob", got)
	}
}

func TestClientSuppliedOperatorIDCannotImpersonate(t *testing.T) {
	gw, mux := setupTestGateway(t)
	rec := do(mux, http.MethodPost, "/api/overrides",
		[]byte(`{"operation":"pause","module_id":"earthworm","operator_id":"operator-alice"}`), bearer("tok-operator-bob"))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400 for a mismatched operator_id", rec.Code)
	}
	if n := len(gw.Audit().Query(context.Background(), AuditFilter{})); n != 0 {
		t.Fatalf("a rejected override wrote %d audit entries", n)
	}
	// The matching id is accepted.
	rec = do(mux, http.MethodPost, "/api/overrides",
		[]byte(`{"operation":"pause","module_id":"earthworm","operator_id":"operator-bob"}`), bearer("tok-operator-bob"))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, want 200 for a matching operator_id", rec.Code)
	}
}

func TestOverrideBodyIsBounded(t *testing.T) {
	_, mux := setupTestGateway(t)
	big := []byte(`{"operation":"pause","module_id":"` + strings.Repeat("a", 1<<20) + `"}`)
	rec := do(mux, http.MethodPost, "/api/overrides", big, bearer("tok-operator-bob"))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400 for an oversized body", rec.Code)
	}
}

func TestOverrideHandlerRefusesRequestsWithoutIdentity(t *testing.T) {
	gw, _ := setupTestGateway(t)
	// Calling the handler directly, bypassing the middleware, must not act on a body-supplied identity.
	b, _ := json.Marshal(OverrideRequest{OperatorID: "operator-alice", Operation: "pause", ModuleID: "earthworm"})
	req := httptest.NewRequest(http.MethodPost, "/api/overrides", bytes.NewReader(b))
	rec := httptest.NewRecorder()
	gw.handleOverrides(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status %d, want 401", rec.Code)
	}
}

func TestResponsesCarrySecurityHeaders(t *testing.T) {
	_, mux := setupTestGateway(t)
	for _, h := range []http.Header{nil, bearer("tok-viewer-vic")} {
		rec := do(mux, http.MethodGet, "/api/health", nil, h)
		if rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("missing security headers (status %d): %v", rec.Code, rec.Header())
		}
	}
}

func TestBearerSchemeIsCaseInsensitive(t *testing.T) {
	gw, mux := setupTestGateway(t)
	gw.SetModuleHealthSource(oneModuleHealth())
	rec := do(mux, http.MethodGet, "/api/health", nil, http.Header{"Authorization": []string{"bearer tok-viewer-vic"}})
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, want 200", rec.Code)
	}
}

// --- configuration ---

func TestNewAuthenticatorValidation(t *testing.T) {
	good := TokenEntry{ID: "alice", Role: RoleOperator, SHA256: hashOf("x")}
	cases := map[string][]TokenEntry{
		"empty":           nil,
		"bad id":          {{ID: "has space", Role: RoleViewer, SHA256: hashOf("x")}},
		"empty id":        {{ID: "", Role: RoleViewer, SHA256: hashOf("x")}},
		"unknown role":    {{ID: "a", Role: "admin", SHA256: hashOf("x")}},
		"short hash":      {{ID: "a", Role: RoleViewer, SHA256: "abcd"}},
		"uppercase hash":  {{ID: "a", Role: RoleViewer, SHA256: strings.ToUpper(hashOf("x"))}},
		"plaintext token": {{ID: "a", Role: RoleViewer, SHA256: "my-secret-token"}},
		"duplicate id":    {good, good},
	}
	for name, entries := range cases {
		if _, err := NewAuthenticator(entries); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
	if a, err := NewAuthenticator([]TokenEntry{good}); err != nil || a.Count() != 1 {
		t.Fatalf("valid config rejected: %v", err)
	}
}

func envOf(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestAuthenticatorFromEnv(t *testing.T) {
	entries := `[{"id":"alice","role":"operator","sha256":"` + hashOf("secret") + `"}]`
	noFile := func(string) ([]byte, error) { return nil, errors.New("no file") }

	// Nothing configured: an error, not an open gateway.
	if _, err := AuthenticatorFromEnv(envOf(nil), noFile); err == nil || !strings.Contains(err.Error(), EnvTokensFile) {
		t.Fatalf("expected a configuration error naming %s, got %v", EnvTokensFile, err)
	}

	// Inline JSON.
	a, err := AuthenticatorFromEnv(envOf(map[string]string{EnvTokens: entries}), noFile)
	if err != nil || a.Count() != 1 || a.IsDisabled() {
		t.Fatalf("inline tokens: %v", err)
	}

	// File takes precedence over inline JSON.
	dir := t.TempDir()
	path := filepath.Join(dir, "tokens.json")
	if err := os.WriteFile(path, []byte(entries), 0o600); err != nil {
		t.Fatal(err)
	}
	a, err = AuthenticatorFromEnv(envOf(map[string]string{EnvTokensFile: path, EnvTokens: "[]"}), os.ReadFile)
	if err != nil || a.Count() != 1 {
		t.Fatalf("file tokens: %v", err)
	}

	// Unreadable file and invalid JSON are errors.
	if _, err := AuthenticatorFromEnv(envOf(map[string]string{EnvTokensFile: filepath.Join(dir, "missing")}), os.ReadFile); err == nil {
		t.Error("expected an error for a missing file")
	}
	if _, err := AuthenticatorFromEnv(envOf(map[string]string{EnvTokens: "{not json"}), noFile); err == nil {
		t.Error("expected an error for invalid JSON")
	}

	// Explicit opt-out.
	a, err = AuthenticatorFromEnv(envOf(map[string]string{EnvAuth: "Disabled"}), noFile)
	if err != nil || !a.IsDisabled() {
		t.Fatalf("disabled: %v", err)
	}
}

func TestAllowDisabledForLoopbackOnly(t *testing.T) {
	for _, ok := range []string{"127.0.0.1:8080", "localhost:8080", "[::1]:8080", "127.1.2.3:9"} {
		if err := AllowDisabledFor(ok); err != nil {
			t.Errorf("%s should be allowed: %v", ok, err)
		}
	}
	for _, bad := range []string{":8080", "0.0.0.0:8080", "[::]:8080", "10.0.0.5:8080", "example.com:8080", "garbage"} {
		if err := AllowDisabledFor(bad); err == nil {
			t.Errorf("%s must be refused", bad)
		}
	}
}

func TestDisabledAuthenticatorActsAsNamedDevOperator(t *testing.T) {
	t.Setenv(EnvLegacyOverrides, "enabled")
	gw := NewGateway()
	gw.SetAuthenticator(DisabledAuthenticator())
	mux := http.NewServeMux()
	gw.RegisterRoutes(mux)

	rec := do(mux, http.MethodPost, "/api/overrides", []byte(`{"operation":"pause","module_id":"earthworm"}`), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	entries := gw.Audit().Query(context.Background(), AuditFilter{})
	if len(entries) != 1 || entries[0].OperatorID != "anonymous-dev" {
		t.Fatalf("audit = %+v, want anonymous-dev", entries)
	}
}

func TestProtectWrapsOtherHandlers(t *testing.T) {
	gw, _ := setupTestGateway(t)
	h := gw.Protect(RoleViewer, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, ok := IdentityFrom(r.Context())
		if !ok {
			t.Error("identity missing in context")
		}
		_, _ = w.Write([]byte(id.ID))
	}))
	if rec := do(h, http.MethodGet, "/x", nil, nil); rec.Code != http.StatusUnauthorized {
		t.Errorf("no token: %d", rec.Code)
	}
	rec := do(h, http.MethodGet, "/x", nil, bearer("tok-viewer-vic"))
	if rec.Code != http.StatusOK || rec.Body.String() != "viewer-vic" {
		t.Errorf("got %d %q", rec.Code, rec.Body.String())
	}
}
