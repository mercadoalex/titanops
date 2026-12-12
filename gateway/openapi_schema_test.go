package gateway

// A small OpenAPI 3.1 reader and JSON Schema checker for the conformance test.
//
// kin-openapi was considered and not used: it brings a tree of transitive modules and
// a newer Go version than CI uses, for a check that needs a few keywords. This file
// uses gopkg.in/yaml.v3, which other modules of the workspace already depend on, and
// supports exactly the keywords that api/openapi/titanops-v1.yaml uses. A keyword it
// does not know makes the test fail, so the checker can never skip a rule silently.

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// specPath returns the OpenAPI file, relative to this source file, so the test works
// from any working directory.
func specPath() string {
	_, file, _, _ := runtime.Caller(0)
	p := filepath.Join(filepath.Dir(file), "..", "api", "openapi", "titanops-v1.yaml")
	if _, err := os.Stat(p); err != nil {
		// Built with -trimpath the source path is not a file path: use the package directory.
		p = filepath.Join("..", "api", "openapi", "titanops-v1.yaml")
	}
	return p
}

type spec struct{ doc map[string]any }

func loadSpec() (*spec, error) {
	raw, err := os.ReadFile(specPath())
	if err != nil {
		return nil, err
	}
	var doc map[string]any
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	return &spec{doc: doc}, nil
}

// at walks a path of map keys.
func at(v any, keys ...string) any {
	for _, k := range keys {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[k]
	}
	return v
}

// resolve follows a local $ref ("#/a/b/c").
func (s *spec) resolve(v any) (any, error) {
	for i := 0; i < 20; i++ {
		m, ok := v.(map[string]any)
		if !ok {
			return v, nil
		}
		ref, ok := m["$ref"].(string)
		if !ok {
			return v, nil
		}
		if !strings.HasPrefix(ref, "#/") {
			return nil, fmt.Errorf("unsupported $ref %q", ref)
		}
		v = at(s.doc, strings.Split(ref[2:], "/")...)
		if v == nil {
			return nil, fmt.Errorf("dangling $ref %q", ref)
		}
	}
	return nil, fmt.Errorf("$ref loop")
}

// operation is one method of one path in the spec.
type operation struct {
	Method, Path, ID, Status string
	Scopes                   []string
	Public                   bool
	Node                     map[string]any
}

func (s *spec) operations() []operation {
	var ops []operation
	paths, _ := s.doc["paths"].(map[string]any)
	for path, item := range paths {
		im, _ := item.(map[string]any)
		for method, o := range im {
			om, ok := o.(map[string]any)
			if !ok {
				continue
			}
			op := operation{Method: strings.ToUpper(method), Path: path, Node: om}
			op.ID, _ = om["operationId"].(string)
			op.Status, _ = om["x-status"].(string)
			if sc, ok := om["x-required-scopes"].([]any); ok {
				for _, x := range sc {
					op.Scopes = append(op.Scopes, fmt.Sprint(x))
				}
			}
			if sec, ok := om["security"].([]any); ok && len(sec) == 0 {
				op.Public = true
			}
			ops = append(ops, op)
		}
	}
	return ops
}

// responseNode returns the resolved response object for a status code.
func (s *spec) responseNode(op operation, status int) (map[string]any, bool) {
	resp, ok := at(op.Node, "responses", fmt.Sprint(status)).(map[string]any)
	if !ok {
		return nil, false
	}
	r, err := s.resolve(resp)
	if err != nil {
		return nil, false
	}
	m, ok := r.(map[string]any)
	return m, ok
}

// declares reports whether the operation documents the status, directly or as a global status.
func (s *spec) declares(op operation, status int) bool {
	if _, ok := s.responseNode(op, status); ok {
		return true
	}
	_, ok := at(s.doc, "x-global-responses", fmt.Sprint(status)).(map[string]any)
	return ok
}

// schemaFor returns the schema of a response media type.
func (s *spec) schemaFor(op operation, status int, mediaType string) (any, bool) {
	resp, ok := s.responseNode(op, status)
	if !ok {
		return nil, false
	}
	sch := at(resp, "content", mediaType, "schema")
	return sch, sch != nil
}

// ignoredKeywords are annotations that do not constrain a value.
var ignoredKeywords = map[string]bool{
	"description": true, "examples": true, "default": true, "title": true,
	"style": true, "explode": true, "summary": true,
}

// check validates v (decoded with encoding/json) against schema and returns every violation.
func (s *spec) check(schema any, v any, path string) []string {
	sch, err := s.resolve(schema)
	if err != nil {
		return []string{path + ": " + err.Error()}
	}
	m, ok := sch.(map[string]any)
	if !ok {
		return []string{path + ": schema is not an object"}
	}
	var errs []string
	add := func(format string, a ...any) { errs = append(errs, path+": "+fmt.Sprintf(format, a...)) }

	for k := range m {
		switch k {
		case "type", "properties", "required", "additionalProperties", "items", "enum", "const",
			"pattern", "format", "minimum", "maximum", "minLength", "maxLength", "minItems",
			"maxItems", "maxProperties", "oneOf", "allOf":
		default:
			if !ignoredKeywords[k] && !strings.HasPrefix(k, "x-") {
				add("unsupported schema keyword %q (extend openapi_schema_test.go)", k)
			}
		}
	}

	if all, ok := m["allOf"].([]any); ok {
		for _, sub := range all {
			errs = append(errs, s.check(sub, v, path)...)
		}
	}
	if one, ok := m["oneOf"].([]any); ok {
		matches := 0
		for _, sub := range one {
			if len(s.check(sub, v, path)) == 0 {
				matches++
			}
		}
		if matches != 1 {
			add("matches %d of the oneOf branches, want 1", matches)
		}
	}

	if t, ok := m["type"]; ok {
		if !typeMatches(t, v) {
			add("type is %s, want %v", jsonType(v), t)
			return errs
		}
	}
	if c, ok := m["const"]; ok && fmt.Sprint(c) != fmt.Sprint(v) {
		add("value is not the constant %v", c)
	}
	// An open enum may grow: clients treat an unknown value as "other", so it is not enforced.
	if en, ok := m["enum"].([]any); ok && m["x-open-enum"] != true {
		found := false
		for _, e := range en {
			if fmt.Sprint(e) == fmt.Sprint(v) {
				found = true
			}
		}
		if !found {
			add("value %v is not in the enum", v)
		}
	}

	switch x := v.(type) {
	case string:
		if p, ok := m["pattern"].(string); ok {
			if !regexp.MustCompile(p).MatchString(x) {
				add("does not match pattern %s", p)
			}
		}
		if n, ok := num(m["minLength"]); ok && float64(len([]rune(x))) < n {
			add("shorter than %v", n)
		}
		if n, ok := num(m["maxLength"]); ok && float64(len([]rune(x))) > n {
			add("longer than %v", n)
		}
		if m["format"] == "date-time" {
			if _, err := time.Parse(time.RFC3339Nano, x); err != nil {
				add("not an RFC 3339 date-time")
			}
		}
	case float64:
		if n, ok := num(m["minimum"]); ok && x < n {
			add("below minimum %v", n)
		}
		if n, ok := num(m["maximum"]); ok && x > n {
			add("above maximum %v", n)
		}
	case []any:
		if n, ok := num(m["minItems"]); ok && float64(len(x)) < n {
			add("fewer than %v items", n)
		}
		if n, ok := num(m["maxItems"]); ok && float64(len(x)) > n {
			add("more than %v items", n)
		}
		if it, ok := m["items"]; ok {
			for i, e := range x {
				errs = append(errs, s.check(it, e, fmt.Sprintf("%s[%d]", path, i))...)
			}
		}
	case map[string]any:
		props, _ := m["properties"].(map[string]any)
		if req, ok := m["required"].([]any); ok {
			for _, r := range req {
				if _, present := x[fmt.Sprint(r)]; !present {
					add("missing required property %q", r)
				}
			}
		}
		if n, ok := num(m["maxProperties"]); ok && float64(len(x)) > n {
			add("more than %v properties", n)
		}
		for k, val := range x {
			if ps, ok := props[k]; ok {
				errs = append(errs, s.check(ps, val, path+"."+k)...)
				continue
			}
			switch ap := m["additionalProperties"].(type) {
			case bool:
				if !ap {
					add("unexpected property %q", k)
				}
			case map[string]any:
				errs = append(errs, s.check(ap, val, path+"."+k)...)
			}
		}
	}
	return errs
}

func num(v any) (float64, bool) {
	switch n := v.(type) {
	case int:
		return float64(n), true
	case float64:
		return n, true
	}
	return 0, false
}

func jsonType(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case float64:
		if x == math.Trunc(x) {
			return "integer"
		}
		return "number"
	case string:
		return "string"
	case []any:
		return "array"
	case map[string]any:
		return "object"
	}
	return fmt.Sprintf("%T", v)
}

func typeMatches(t any, v any) bool {
	switch tt := t.(type) {
	case string:
		jt := jsonType(v)
		return jt == tt || (tt == "number" && jt == "integer")
	case []any:
		for _, x := range tt {
			if typeMatches(x, v) {
				return true
			}
		}
	}
	return false
}

// decodeJSON decodes a response body the way a client would.
func decodeJSON(body []byte) (any, error) {
	var v any
	if err := json.Unmarshal(body, &v); err != nil {
		return nil, err
	}
	return v, nil
}
