package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mercadoalex/titanops/cmd/titanops-mcp/internal/client"
)

var fixedTime = time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)

func canary(t testing.TB) string {
	t.Helper()
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return "canary-" + hex.EncodeToString(b)
}

// syncBuf is a goroutine safe log buffer.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// session starts the server over an in-memory transport and returns a client session.
func session(t *testing.T, gw Gateway, token string, maxPages int) (*mcp.ClientSession, *syncBuf) {
	t.Helper()
	logs := &syncBuf{}
	srv, err := New(Options{
		Gateway: gw, Version: "test", MaxPages: maxPages, Token: token,
		Logger: slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		Now:    func() time.Time { return fixedTime },
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	st, ct := mcp.NewInMemoryTransports()
	ss, err := srv.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close(); _ = ss.Close() })
	return cs, logs
}

// call runs a tool and returns the result and its text.
func call(t *testing.T, cs *mcp.ClientSession, name string, args any) (*mcp.CallToolResult, string) {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("CallTool %s: %v", name, err)
	}
	if len(res.Content) != 1 {
		t.Fatalf("%s: %d content items, want 1", name, len(res.Content))
	}
	tc, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("%s: content is %T", name, res.Content[0])
	}
	return res, tc.Text
}

func decodeEnvelope(t *testing.T, text string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(text), &m); err != nil {
		t.Fatalf("result is not JSON: %v\n%.300s", err, text)
	}
	return m
}

// resolvePath returns the values a path of untrusted_fields selects in data. "[]" iterates
// an array and "*" the values of an object.
func resolvePath(data any, path string) []any {
	cur := []any{data}
	for _, seg := range strings.Split(path, ".") {
		var next []any
		for _, c := range cur {
			switch {
			case seg == "*":
				if m, ok := c.(map[string]any); ok {
					for _, v := range m {
						next = append(next, v)
					}
				}
			case strings.HasSuffix(seg, "[]"):
				if m, ok := c.(map[string]any); ok {
					if arr, ok := m[strings.TrimSuffix(seg, "[]")].([]any); ok {
						next = append(next, arr...)
					}
				}
			default:
				if m, ok := c.(map[string]any); ok {
					if v, ok := m[seg]; ok {
						next = append(next, v)
					}
				}
			}
		}
		cur = next
	}
	return cur
}

// stub is a Gateway that returns what the test sets and counts calls.
type stub struct {
	calls atomic.Int32

	info    func() (client.PlatformInfo, client.Meta, error)
	health  func() (client.ModuleHealthList, client.Meta, error)
	inc     func(client.IncidentQuery) (client.IncidentPage, client.Meta, error)
	act     func(client.ActionQuery) (client.ActionPage, client.Meta, error)
	explain func(string) (client.ActionExplanation, client.Meta, error)
	audit   func(client.AuditQuery) (client.AuditEntryPage, client.Meta, error)
	risk    func() (client.OllinAISummary, client.Meta, error)
}

func (s *stub) GetInfo(context.Context) (client.PlatformInfo, client.Meta, error) {
	s.calls.Add(1)
	return s.info()
}

func (s *stub) ListModuleHealth(context.Context) (client.ModuleHealthList, client.Meta, error) {
	s.calls.Add(1)
	return s.health()
}

func (s *stub) ListIncidents(_ context.Context, q client.IncidentQuery) (client.IncidentPage, client.Meta, error) {
	s.calls.Add(1)
	return s.inc(q)
}

func (s *stub) ListActions(_ context.Context, q client.ActionQuery) (client.ActionPage, client.Meta, error) {
	s.calls.Add(1)
	return s.act(q)
}

func (s *stub) GetActionExplanation(_ context.Context, id string) (client.ActionExplanation, client.Meta, error) {
	s.calls.Add(1)
	return s.explain(id)
}

func (s *stub) ListAuditEntries(_ context.Context, q client.AuditQuery) (client.AuditEntryPage, client.Meta, error) {
	s.calls.Add(1)
	return s.audit(q)
}

func (s *stub) GetOllinAI(context.Context) (client.OllinAISummary, client.Meta, error) {
	s.calls.Add(1)
	return s.risk()
}

// failing returns a stub whose every method fails with err.
func failing(err error) *stub {
	return &stub{
		info: func() (client.PlatformInfo, client.Meta, error) { return client.PlatformInfo{}, client.Meta{}, err },
		health: func() (client.ModuleHealthList, client.Meta, error) {
			return client.ModuleHealthList{}, client.Meta{}, err
		},
		inc: func(client.IncidentQuery) (client.IncidentPage, client.Meta, error) {
			return client.IncidentPage{}, client.Meta{}, err
		},
		act: func(client.ActionQuery) (client.ActionPage, client.Meta, error) {
			return client.ActionPage{}, client.Meta{}, err
		},
		explain: func(string) (client.ActionExplanation, client.Meta, error) {
			return client.ActionExplanation{}, client.Meta{}, err
		},
		audit: func(client.AuditQuery) (client.AuditEntryPage, client.Meta, error) {
			return client.AuditEntryPage{}, client.Meta{}, err
		},
		risk: func() (client.OllinAISummary, client.Meta, error) { return client.OllinAISummary{}, client.Meta{}, err },
	}
}

// allTools lists the tool names with valid minimal arguments.
var allTools = map[string]any{
	"get_platform_info":    map[string]any{},
	"get_module_health":    map[string]any{},
	"get_recent_incidents": map[string]any{},
	"list_actions":         map[string]any{},
	"explain_action":       map[string]any{"action_id": "act-1"},
	"get_audit_trail":      map[string]any{},
	"get_deployment_risk":  map[string]any{},
}
