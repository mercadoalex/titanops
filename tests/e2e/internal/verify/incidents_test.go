package verify

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const testToken = "tok-for-tests-0123456789"

// fakeGateway serves the two collections the verifier reads, behind a bearer token.
type fakeGateway struct {
	mu        sync.Mutex
	incidents []v1Incident
	actions   []v1Action
	status    int // forced status for the lists, 0 = normal
	hits      int
	srv       *httptest.Server
	ready     bool
}

func newFakeGateway(t *testing.T) *fakeGateway {
	t.Helper()
	g := &fakeGateway{ready: true}
	mux := http.NewServeMux()
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		defer g.mu.Unlock()
		if !g.ready {
			http.Error(w, "not ready", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	list := func(pick func() any) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			g.mu.Lock()
			defer g.mu.Unlock()
			g.hits++
			if r.Header.Get("Authorization") != "Bearer "+testToken {
				http.Error(w, "no", http.StatusUnauthorized)
				return
			}
			if g.status != 0 {
				http.Error(w, "forced", g.status)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"items": pick()})
		}
	}
	mux.HandleFunc("/v1/incidents", list(func() any { return nonNil(g.incidents) }))
	mux.HandleFunc("/v1/actions", list(func() any { return nonNil(g.actions) }))
	g.srv = httptest.NewServer(mux)
	t.Cleanup(g.srv.Close)
	return g
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func (g *fakeGateway) addIncident(modules ...string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.incidents = append(g.incidents, v1Incident{ID: "inc-" + strings.Join(modules, "-"), Modules: modules, Confidence: 80, DetectedAt: time.Now().UTC()})
}

func tokenFile(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func incArgs(g *fakeGateway, t *testing.T, extra ...string) []string {
	return append([]string{"incidents", "--scenario", "inc", "--url", g.srv.URL, "--token-file", tokenFile(t, testToken+"\n"),
		"--interval", "50ms"}, extra...)
}

func TestIncidentsFoundWithTheExactModules(t *testing.T) {
	g := newFakeGateway(t)
	g.addIncident("quack", "earthworm") // order does not matter
	code, line := run(t, incArgs(g, t, "--modules", "earthworm,quack", "--claimed-module", "tlapix", "--timeout", "5s")...)
	wantPass(t, code, line, "inc")
	if !strings.Contains(line, "modules=earthworm,quack") {
		t.Fatalf("line: %q", line)
	}
	if strings.Contains(line, testToken) {
		t.Fatal("the token is printed")
	}
}

func TestIncidentsAppearsAfterAWhile(t *testing.T) {
	g := newFakeGateway(t)
	go func() { time.Sleep(400 * time.Millisecond); g.addIncident("earthworm", "quack") }()
	code, line := run(t, incArgs(g, t, "--modules", "earthworm,quack", "--timeout", "10s")...)
	wantPass(t, code, line, "inc")
}

func TestIncidentsTimesOutWithoutAnIncident(t *testing.T) {
	g := newFakeGateway(t)
	code, line := run(t, incArgs(g, t, "--modules", "earthworm,quack", "--timeout", "1s")...)
	wantFail(t, code, line, "inc", "timed out")
}

func TestIncidentsFailsForAWrongModuleSet(t *testing.T) {
	g := newFakeGateway(t)
	g.addIncident("earthworm", "tlapix")
	code, line := run(t, incArgs(g, t, "--modules", "earthworm,quack", "--timeout", "1s")...)
	wantFail(t, code, line, "inc", "no incident with exactly modules")
	// A superset is not the wanted set either.
	g2 := newFakeGateway(t)
	g2.addIncident("earthworm", "quack", "tlapix")
	code, line = run(t, incArgs(g2, t, "--modules", "earthworm,quack", "--timeout", "1s")...)
	wantFail(t, code, line, "inc", "no incident with exactly modules")
}

func TestIncidentsFailsWhenTheClaimedModuleReachedTheEngine(t *testing.T) {
	g := newFakeGateway(t)
	g.addIncident("earthworm", "tlapix")
	code, line := run(t, incArgs(g, t, "--modules", "earthworm,tlapix", "--claimed-module", "tlapix", "--timeout", "5s")...)
	wantFail(t, code, line, "inc", `claimed module "tlapix"`)
}

func TestIncidentsIgnoresIncidentsBeforeTheCutoff(t *testing.T) {
	g := newFakeGateway(t)
	g.mu.Lock()
	g.incidents = []v1Incident{{ID: "old", Modules: []string{"earthworm", "quack"}, DetectedAt: time.Now().Add(-time.Hour).UTC()}}
	g.mu.Unlock()
	cutoff := time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)
	code, line := run(t, incArgs(g, t, "--modules", "earthworm,quack", "--detected-after", cutoff, "--timeout", "1s")...)
	wantFail(t, code, line, "inc", "timed out")
}

func TestIncidentsFailsFastForABadToken(t *testing.T) {
	g := newFakeGateway(t)
	g.addIncident("earthworm", "quack")
	args := []string{"incidents", "--url", g.srv.URL, "--token-file", tokenFile(t, "wrong"), "--modules", "earthworm,quack", "--timeout", "30s", "--interval", "50ms"}
	start := time.Now()
	code, line := run(t, args...)
	wantFail(t, code, line, "incidents", "401")
	if time.Since(start) > 5*time.Second {
		t.Fatal("polled a rejected token until the timeout")
	}
	if strings.Contains(line, "wrong") && strings.Contains(line, "Bearer") {
		t.Fatalf("line: %q", line)
	}
}

func TestIncidentsWantNone(t *testing.T) {
	cutoff := time.Now().Add(-time.Second).UTC().Format(time.RFC3339)
	g := newFakeGateway(t)
	code, line := run(t, incArgs(g, t, "--want-none", "--detected-after", cutoff, "--observe", "600ms")...)
	wantPass(t, code, line, "inc")
	if !strings.Contains(line, "no incident and no action") {
		t.Fatalf("line: %q", line)
	}
	if g.hits < 4 { // at least two polls of each list over the window
		t.Fatalf("observed with %d requests only", g.hits)
	}

	// An incident that shows up in the middle of the window fails the run.
	g2 := newFakeGateway(t)
	go func() { time.Sleep(300 * time.Millisecond); g2.addIncident("earthworm") }()
	code, line = run(t, incArgs(g2, t, "--want-none", "--detected-after", cutoff, "--observe", "3s")...)
	wantFail(t, code, line, "inc", "none was expected")

	// So does an action.
	g3 := newFakeGateway(t)
	g3.mu.Lock()
	g3.actions = []v1Action{{ID: "act-1", Module: "earthworm", ActionType: "cordon_node", Time: time.Now().UTC()}}
	g3.mu.Unlock()
	code, line = run(t, incArgs(g3, t, "--want-none", "--detected-after", cutoff, "--observe", "600ms")...)
	wantFail(t, code, line, "inc", "action act-1")

	// An old incident before the cutoff does not count.
	g4 := newFakeGateway(t)
	g4.mu.Lock()
	g4.incidents = []v1Incident{{ID: "old", Modules: []string{"a"}, DetectedAt: time.Now().Add(-time.Hour).UTC()}}
	g4.mu.Unlock()
	code, line = run(t, incArgs(g4, t, "--want-none", "--detected-after", cutoff, "--observe", "300ms")...)
	wantPass(t, code, line, "inc")
}

// A gateway that cannot answer must not look like silence.
func TestIncidentsWantNoneFailsWhenTheGatewayErrors(t *testing.T) {
	g := newFakeGateway(t)
	g.mu.Lock()
	g.status = http.StatusServiceUnavailable
	g.mu.Unlock()
	cutoff := time.Now().Add(-time.Second).UTC().Format(time.RFC3339)
	code, line := run(t, incArgs(g, t, "--want-none", "--detected-after", cutoff, "--observe", "300ms")...)
	wantFail(t, code, line, "inc", "503")
}

func TestIncidentsUsageErrors(t *testing.T) {
	g := newFakeGateway(t)
	tf := tokenFile(t, testToken)
	for name, args := range map[string][]string{
		"no modules":        {"incidents", "--url", g.srv.URL, "--token-file", tf},
		"want-none no time": {"incidents", "--url", g.srv.URL, "--token-file", tf, "--want-none"},
		"bad time":          {"incidents", "--url", g.srv.URL, "--token-file", tf, "--want-none", "--detected-after", "yesterday"},
		"bad url":           {"incidents", "--url", "ftp://x", "--token-file", tf, "--modules", "a,b"},
		"no token":          {"incidents", "--url", g.srv.URL, "--modules", "a,b"},
	} {
		if code, line := run(t, args...); code != ExitUsage || !strings.HasPrefix(line, "E2E-FAIL ") {
			t.Errorf("%s: exit %d %q", name, code, line)
		}
	}
	if code, line := run(t, "incidents", "--url", g.srv.URL, "--token-file", filepath.Join(t.TempDir(), "missing"), "--modules", "a,b"); code != ExitFail {
		t.Errorf("missing token file: %d %q", code, line)
	}
}

func TestReady(t *testing.T) {
	g := newFakeGateway(t)
	code, line := run(t, "ready", "--url", g.srv.URL, "--interval", "50ms", "--timeout", "5s")
	wantPass(t, code, line, "ready")

	g.mu.Lock()
	g.ready = false
	g.mu.Unlock()
	code, line = run(t, "ready", "--url", g.srv.URL, "--interval", "50ms", "--timeout", "500ms")
	wantFail(t, code, line, "ready", "status 503")

	go func() { time.Sleep(300 * time.Millisecond); g.mu.Lock(); g.ready = true; g.mu.Unlock() }()
	code, line = run(t, "ready", "--url", g.srv.URL, "--interval", "50ms", "--timeout", "10s")
	wantPass(t, code, line, "ready")
}
