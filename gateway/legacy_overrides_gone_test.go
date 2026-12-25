package gateway

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

// Tests of F2.4c: legacy /api/overrides answers 410 Gone unless EnvLegacyOverrides is
// exactly "enabled". The legacy handler had no If-Match guard.

const legacyPauseBody = `{"operation":"pause","module_id":"earthworm"}`

var jsonCT = http.Header{"Content-Type": {"application/json"}}

// legacyApproveAttempt sends an approve for a pending action through /api/overrides and
// returns what a 410 must leave untouched.
func legacyApproveAttempt(t *testing.T, method string) (*Gateway, int, int, string) {
	t.Helper()
	gw, mux := seededGateway(t)
	if outcomeOf(gw, "act-1") != "pending" {
		t.Fatal("fixture: act-1 is not pending")
	}
	before := len(gw.audit.All(context.Background()))
	rec := sendRaw(mux, method, "/api/overrides", "operator-alice",
		`{"operation":"approve","action_id":"act-1"}`, jsonCT)
	sp, err := loadSpec()
	if err != nil {
		t.Fatal(err)
	}
	if rec.Code == http.StatusGone {
		checkProblem(t, sp, method+" /api/overrides", rec, http.StatusGone, CodeGone)
		for _, h := range []string{"Deprecation", "Sunset", "Link"} {
			if rec.Header().Get(h) == "" {
				t.Errorf("%s: no %s header", method, h)
			}
		}
		if !strings.Contains(rec.Header().Get("Link"), "/v1/actions/%7Baction_id%7D/approve") {
			t.Errorf("%s: Link %q does not name the /v1 successor", method, rec.Header().Get("Link"))
		}
		if !strings.Contains(rec.Body.String(), "/v1/actions/{action_id}/approve") {
			t.Errorf("%s: detail does not name the /v1 routes: %s", method, rec.Body.String())
		}
	}
	return gw, rec.Code, len(gw.audit.All(context.Background())) - before, outcomeOf(gw, "act-1")
}

func TestLegacyOverridesAnswer410ByDefault(t *testing.T) {
	for _, m := range []string{"POST", "GET", "PUT", "DELETE"} {
		_, code, added, outcome := legacyApproveAttempt(t, m)
		if code != http.StatusGone {
			t.Errorf("%s: status %d, want 410", m, code)
		}
		if outcome != "pending" {
			t.Errorf("%s: action outcome %q, want pending (the 410 handler must not touch the store)", m, outcome)
		}
		if added != 0 {
			t.Errorf("%s: %d audit entries added, want 0", m, added)
		}
	}
}

func TestLegacyOverridesGoneDoesNotReadTheBody(t *testing.T) {
	_, mux := seededGateway(t)
	big := `{"operation":"pause","reason":"` + strings.Repeat("a", maxOverrideBodyBytes*2) + `"}`
	if rec := sendRaw(mux, "POST", "/api/overrides", "operator-alice", big, jsonCT); rec.Code != http.StatusGone {
		t.Errorf("oversized body: %d, want 410", rec.Code)
	}
	if rec := sendRaw(mux, "POST", "/api/overrides", "operator-alice", `{`, jsonCT); rec.Code != http.StatusGone {
		t.Errorf("malformed body: %d, want 410", rec.Code)
	}
}

func TestLegacyOverridesGoneKeepsAuthFirst(t *testing.T) {
	_, mux := seededGateway(t)
	if rec := sendRaw(mux, "POST", "/api/overrides", "", legacyPauseBody, jsonCT); rec.Code != http.StatusUnauthorized {
		t.Errorf("no token: %d, want 401", rec.Code)
	}
	if rec := sendRaw(mux, "POST", "/api/overrides", "viewer-vic", legacyPauseBody, jsonCT); rec.Code != http.StatusForbidden {
		t.Errorf("viewer: %d, want 403", rec.Code)
	}
}

func TestLegacyOverridesFlag(t *testing.T) {
	for _, tc := range []struct {
		val  string
		want int
	}{
		{"", http.StatusGone},
		{"enabled", http.StatusOK},
		{"true", http.StatusGone},
		{"1", http.StatusGone},
		{"ENABLED", http.StatusGone},
		{" enabled", http.StatusGone},
		{"disabled", http.StatusGone},
	} {
		t.Run("value="+tc.val, func(t *testing.T) {
			t.Setenv(EnvLegacyOverrides, tc.val)
			gw, mux := seededGateway(t)
			if gw.LegacyOverridesEnabled() != (tc.val == "enabled") {
				t.Errorf("LegacyOverridesEnabled = %v", gw.LegacyOverridesEnabled())
			}
			rec := sendRaw(mux, "POST", "/api/overrides", "operator-alice",
				`{"operation":"approve","action_id":"act-1"}`, jsonCT)
			if rec.Code != tc.want {
				t.Fatalf("status %d, want %d: %s", rec.Code, tc.want, rec.Body.String())
			}
			wantOutcome := "pending"
			if tc.want == http.StatusOK {
				wantOutcome = "success"
			}
			if got := outcomeOf(gw, "act-1"); got != wantOutcome {
				t.Errorf("outcome %q, want %q", got, wantOutcome)
			}
			if rec.Header().Get("Deprecation") != "true" {
				t.Error("no Deprecation header")
			}
		})
	}
}

func TestLegacyOverridesEnabledStillAnswers409OnDecided(t *testing.T) {
	t.Setenv(EnvLegacyOverrides, "enabled")
	_, mux := seededGateway(t)
	body := `{"operation":"approve","action_id":"act-1"}`
	if rec := sendRaw(mux, "POST", "/api/overrides", "operator-alice", body, jsonCT); rec.Code != http.StatusOK {
		t.Fatalf("first approve: %d", rec.Code)
	}
	if rec := sendRaw(mux, "POST", "/api/overrides", "operator-alice", body, jsonCT); rec.Code != http.StatusConflict {
		t.Errorf("second approve: %d, want 409", rec.Code)
	}
}
