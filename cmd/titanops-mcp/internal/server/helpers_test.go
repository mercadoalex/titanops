package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"reflect"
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
	return sessionTimeout(t, gw, token, maxPages, 0)
}

// sessionTimeout is session with a call timeout (0 is the default).
func sessionTimeout(t *testing.T, gw Gateway, token string, maxPages int, callTimeout time.Duration) (*mcp.ClientSession, *syncBuf) {
	t.Helper()
	logs := &syncBuf{}
	srv, err := New(Options{
		Gateway: gw, Version: "test", MaxPages: maxPages, CallTimeout: callTimeout, Token: token,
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

// loc is a value that a path selects, with its concrete location in the envelope, such as
// "data.items[0].components.a" (the key of a map has the suffix "#key").
type loc struct {
	where string
	value any
}

// resolveLocs returns what a path of untrusted_fields selects in the envelope env. "[]"
// iterates an array, "*" the values of an object and "~keys" its keys. Null values are
// skipped (an absent next_cursor).
func resolveLocs(env any, path string) []loc {
	cur := []loc{{"", env}}
	join := func(a, b string) string {
		if a == "" {
			return b
		}
		return a + "." + b
	}
	for _, seg := range strings.Split(path, ".") {
		var next []loc
		for _, c := range cur {
			m, isMap := c.value.(map[string]any)
			switch {
			case seg == "*":
				for k, v := range m {
					next = append(next, loc{join(c.where, k), v})
				}
			case seg == "~keys":
				for k := range m {
					next = append(next, loc{join(c.where, k) + "#key", k})
				}
			case strings.HasSuffix(seg, "[]"):
				name := strings.TrimSuffix(seg, "[]")
				if isMap {
					if arr, ok := m[name].([]any); ok {
						for i, v := range arr {
							next = append(next, loc{fmt.Sprintf("%s[%d]", join(c.where, name), i), v})
						}
					}
				}
			default:
				if isMap {
					if v, ok := m[seg]; ok && v != nil {
						next = append(next, loc{join(c.where, seg), v})
					}
				}
			}
		}
		cur = next
	}
	return cur
}

// resolvePath returns the values a path selects in the envelope.
func resolvePath(env any, path string) []any {
	var out []any
	for _, l := range resolveLocs(env, path) {
		out = append(out, l.value)
	}
	return out
}

// stringLeaves lists the location of every string in v, and of every object key that starts
// with keyMarker (the keys of maps in the fixtures). Locations use the form of resolveLocs.
func stringLeaves(where string, v any, keyMarker string, out *[]string) {
	join := func(a, b string) string {
		if a == "" {
			return b
		}
		return a + "." + b
	}
	switch x := v.(type) {
	case string:
		*out = append(*out, where)
	case []any:
		for i, e := range x {
			stringLeaves(fmt.Sprintf("%s[%d]", where, i), e, keyMarker, out)
		}
	case map[string]any:
		for k, e := range x {
			if strings.HasPrefix(k, keyMarker) {
				*out = append(*out, join(where, k)+"#key")
			}
			stringLeaves(join(where, k), e, keyMarker, out)
		}
	}
}

// fillStrings sets every string, slice, map and pointer inside v (a pointer to a struct) to
// a non-empty value, so that every field of a client type appears in the output. Strings
// get the prefix "zz-". A map gets one key "zz-key".
func fillStrings(v reflect.Value, name string) {
	switch v.Kind() {
	case reflect.Pointer:
		if v.IsNil() {
			v.Set(reflect.New(v.Type().Elem()))
		}
		fillStrings(v.Elem(), name)
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			fillStrings(v.Field(i), v.Type().Field(i).Name)
		}
	case reflect.String:
		v.SetString("zz-" + name)
	case reflect.Int, reflect.Int64:
		v.SetInt(7)
	case reflect.Float64:
		v.SetFloat(7)
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Slice:
		s := reflect.MakeSlice(v.Type(), 1, 1)
		fillStrings(s.Index(0), name)
		v.Set(s)
	case reflect.Map:
		m := reflect.MakeMap(v.Type())
		e := reflect.New(v.Type().Elem()).Elem()
		fillStrings(e, name)
		m.SetMapIndex(reflect.ValueOf("zz-key"), e)
		v.Set(m)
	}
}

// filled returns a stub that answers every call with fully populated data and a cursor.
func filled() *stub {
	f := func(p any) { fillStrings(reflect.ValueOf(p).Elem(), "x") }
	return &stub{
		info: func() (client.PlatformInfo, client.Meta, error) {
			var v client.PlatformInfo
			f(&v)
			return v, client.Meta{}, nil
		},
		health: func() (client.ModuleHealthList, client.Meta, error) {
			var v client.ModuleHealthList
			f(&v)
			return v, client.Meta{}, nil
		},
		inc: func(client.IncidentQuery) (client.IncidentPage, client.Meta, error) {
			var v client.IncidentPage
			f(&v)
			return v, client.Meta{}, nil
		},
		act: func(client.ActionQuery) (client.ActionPage, client.Meta, error) {
			var v client.ActionPage
			f(&v)
			return v, client.Meta{}, nil
		},
		explain: func(string) (client.ActionExplanation, client.Meta, error) {
			var v client.ActionExplanation
			f(&v)
			return v, client.Meta{}, nil
		},
		audit: func(client.AuditQuery) (client.AuditEntryPage, client.Meta, error) {
			var v client.AuditEntryPage
			f(&v)
			return v, client.Meta{}, nil
		},
		risk: func() (client.OllinAISummary, client.Meta, error) {
			var v client.OllinAISummary
			f(&v)
			return v, client.Meta{}, nil
		},
	}
}

// stub is a Gateway that returns what the test sets and counts calls.
type stub struct {
	calls atomic.Int32

	info    func() (client.PlatformInfo, client.Meta, error)
	health  func() (client.ModuleHealthList, client.Meta, error)
	inc     func(client.IncidentQuery) (client.IncidentPage, client.Meta, error)
	incCtx  func(context.Context, client.IncidentQuery) (client.IncidentPage, client.Meta, error)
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

func (s *stub) ListIncidents(ctx context.Context, q client.IncidentQuery) (client.IncidentPage, client.Meta, error) {
	s.calls.Add(1)
	if s.incCtx != nil {
		return s.incCtx(ctx, q)
	}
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
