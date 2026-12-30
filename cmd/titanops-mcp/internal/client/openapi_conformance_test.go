package client

import (
	"fmt"
	"os"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// The conformance test compares the client with api/openapi/titanops-v1.yaml, in the style
// of gateway/openapi_conformance_test.go:
//
//   - the client operations are exactly the built-legacy GET operations of the spec,
//   - each has the spec's method, path, scopes (read only) and parameters,
//   - every response struct matches the response schema,
//   - the client cannot reach a write operation.
//
// The checks take a reporter so that the mutation tests below can run them against a
// doctored spec or struct and assert that they notice.

type reporter interface {
	Errorf(format string, args ...any)
}

type collector struct{ msgs []string }

func (c *collector) Errorf(format string, args ...any) {
	c.msgs = append(c.msgs, fmt.Sprintf(format, args...))
}

const specPath = "../../../../api/openapi/titanops-v1.yaml"

type node = map[string]any

func loadSpec(t testing.TB) node {
	t.Helper()
	b, err := os.ReadFile(specPath)
	if err != nil {
		t.Fatal(err)
	}
	return parseSpec(t, b)
}

func parseSpec(t testing.TB, b []byte) node {
	t.Helper()
	var doc node
	if err := yaml.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

// viewerScopes are the scopes of the viewer role of the gateway (gateway/scopes.go). The
// MCP token must hold no more than these.
var viewerScopes = map[string]bool{
	"health:read": true, "incidents:read": true, "actions:read": true,
	"audit:read": true, "integrations:read": true, "events:read": true,
}

var writeScopeRe = regexp.MustCompile(`:(approve|reject|propose|undo|pause|resume)$`)

// responseTypes maps an operation to the struct of its 200 response.
func responseTypes() map[string]reflect.Type {
	return map[string]reflect.Type{
		"getInfo":              reflect.TypeFor[PlatformInfo](),
		"listModuleHealth":     reflect.TypeFor[ModuleHealthList](),
		"listIncidents":        reflect.TypeFor[IncidentPage](),
		"listActions":          reflect.TypeFor[ActionPage](),
		"getActionExplanation": reflect.TypeFor[ActionExplanation](),
		"listAuditEntries":     reflect.TypeFor[AuditEntryPage](),
		"getOllinAI":           reflect.TypeFor[OllinAISummary](),
	}
}

// resolve follows a local $ref until the node is not a reference.
func resolve(doc node, n any) node {
	for i := 0; i < 20; i++ {
		m, ok := n.(node)
		if !ok {
			return nil
		}
		ref, ok := m["$ref"].(string)
		if !ok {
			return m
		}
		cur := any(doc)
		for _, part := range strings.Split(strings.TrimPrefix(ref, "#/"), "/") {
			mm, ok := cur.(node)
			if !ok {
				return nil
			}
			cur = mm[part]
		}
		n = cur
	}
	return nil
}

func sub(m node, keys ...string) any {
	var cur any = m
	for _, k := range keys {
		mm, ok := cur.(node)
		if !ok {
			return nil
		}
		cur = mm[k]
	}
	return cur
}

func str(v any) string { s, _ := v.(string); return s }

func intOf(v any) (int, bool) { n, ok := v.(int); return n, ok }

// specOps returns operationId -> (method, path, operation) of the spec.
type specOp struct {
	ID, Method, Path string
	Op               node
}

func specOperations(doc node) []specOp {
	var out []specOp
	paths, _ := doc["paths"].(node)
	for p, v := range paths {
		item, _ := v.(node)
		for m, o := range item {
			op, ok := o.(node)
			if !ok || str(op["operationId"]) == "" {
				continue
			}
			out = append(out, specOp{ID: str(op["operationId"]), Method: strings.ToUpper(m), Path: p, Op: op})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// checkOperations is the main check. clientMethods is the list of exported methods of
// *Client, types maps an operationId to its response struct.
func checkOperations(r reporter, doc node, ops []Operation, clientMethods []string, types map[string]reflect.Type, httpMethod string) {
	if httpMethod != "GET" {
		r.Errorf("the client HTTP method is %q, want GET", httpMethod)
	}
	all := specOperations(doc)
	byID := map[string]specOp{}
	for _, o := range all {
		byID[o.ID] = o
	}

	// The set of client operations equals the set of built-legacy GET operations.
	want := map[string]bool{}
	for _, o := range all {
		if o.Method == "GET" && str(o.Op["x-status"]) == "built-legacy" {
			want[o.ID] = true
		}
	}
	have := map[string]bool{}
	for _, op := range ops {
		have[op.ID] = true
		if !want[op.ID] {
			r.Errorf("client operation %s is not a built-legacy GET operation of the spec", op.ID)
		}
	}
	for id := range want {
		if !have[id] {
			r.Errorf("the spec has the built GET operation %s and the client has no method for it (add it, or record why not)", id)
		}
	}

	// The exported methods of the client are exactly the operations.
	goMethods := map[string]bool{}
	for _, op := range ops {
		goMethods[op.GoMethod] = true
	}
	for _, m := range clientMethods {
		if !goMethods[m] {
			r.Errorf("*Client has the exported method %s that is not a listed operation", m)
		}
	}
	for m := range goMethods {
		found := false
		for _, cm := range clientMethods {
			found = found || cm == m
		}
		if !found {
			r.Errorf("operation method %s does not exist on *Client", m)
		}
	}

	for _, op := range ops {
		so, ok := byID[op.ID]
		if !ok {
			r.Errorf("%s: no such operationId in the spec", op.ID)
			continue
		}
		if so.Method != Method {
			r.Errorf("%s: the spec method is %s, the client sends %s", op.ID, so.Method, Method)
		}
		if so.Path != op.Path {
			r.Errorf("%s: the spec path is %s, the client uses %s", op.ID, so.Path, op.Path)
		}
		if _, hasWrite := sub(doc, "paths", op.Path, "get").(node); !hasWrite {
			r.Errorf("%s: the spec path %s has no GET operation", op.ID, op.Path)
		}
		if s := str(so.Op["x-status"]); s != "built-legacy" {
			r.Errorf("%s: x-status is %q, want built-legacy", op.ID, s)
		}
		scopes, _ := so.Op["x-required-scopes"].([]any)
		if len(scopes) == 0 {
			r.Errorf("%s: no x-required-scopes", op.ID)
		}
		for _, s := range scopes {
			sc := str(s)
			if !viewerScopes[sc] || writeScopeRe.MatchString(sc) {
				r.Errorf("%s: scope %q is not a viewer read scope", op.ID, sc)
			}
		}
		checkParams(r, doc, op, so)
		if typ, ok := types[op.ID]; !ok {
			r.Errorf("%s: no response struct registered", op.ID)
		} else {
			schema := resolve(doc, sub(so.Op, "responses", "200", "content", "application/json", "schema"))
			if schema == nil {
				r.Errorf("%s: no 200 application/json schema", op.ID)
			} else {
				checkStruct(r, doc, op.ID, typ, schema)
			}
		}
	}

	// No write operation is reachable: every operation the client lists is a GET that
	// exists in the spec, and the client has no other HTTP verb (checked above). Also
	// check that no listed path template carries a write operation id.
	writeIDs := map[string]bool{}
	for _, o := range all {
		if o.Method != "GET" {
			writeIDs[o.Path+" "+o.Method] = true
		}
	}
	for _, op := range ops {
		for _, verb := range []string{"POST", "PUT", "PATCH", "DELETE"} {
			if writeIDs[op.Path+" "+verb] && httpMethod != "GET" {
				r.Errorf("%s: the path has %s in the spec and the client method is %s", op.ID, verb, httpMethod)
			}
		}
	}
}

func specQueryParams(doc node, so specOp) map[string]node {
	out := map[string]node{}
	params, _ := so.Op["parameters"].([]any)
	for _, p := range params {
		pm := resolve(doc, p)
		if pm != nil && str(pm["in"]) == "query" {
			out[str(pm["name"])] = pm
		}
	}
	return out
}

func checkParams(r reporter, doc node, op Operation, so specOp) {
	spec := specQueryParams(doc, so)
	seen := map[string]bool{}
	for _, p := range op.Params {
		seen[p.Name] = true
		sp, ok := spec[p.Name]
		if !ok {
			r.Errorf("%s: query parameter %s is not declared in the spec", op.ID, p.Name)
			continue
		}
		schema := resolve(doc, sp["schema"])
		if schema == nil {
			r.Errorf("%s: %s has no schema", op.ID, p.Name)
			continue
		}
		if t := str(schema["type"]); t != p.Type {
			r.Errorf("%s: %s has type %s in the spec and %s in the client", op.ID, p.Name, t, p.Type)
			continue
		}
		switch p.Type {
		case "integer":
			if mn, _ := intOf(schema["minimum"]); mn != p.Min {
				r.Errorf("%s: %s minimum %d in the spec, %d in the client", op.ID, p.Name, mn, p.Min)
			}
			if mx, _ := intOf(schema["maximum"]); mx != p.Max {
				r.Errorf("%s: %s maximum %d in the spec, %d in the client", op.ID, p.Name, mx, p.Max)
			}
		case "string":
			checkStringSchema(r, doc, op.ID+": "+p.Name, schema, p)
		case "array":
			if mi, _ := intOf(schema["maxItems"]); mi != p.MaxItems {
				r.Errorf("%s: %s maxItems %d in the spec, %d in the client", op.ID, p.Name, mi, p.MaxItems)
			}
			items := resolve(doc, schema["items"])
			if items == nil {
				r.Errorf("%s: %s has no items schema", op.ID, p.Name)
				break
			}
			checkItemSchema(r, op.ID+": "+p.Name, items, p)
		}
	}
	for name := range spec {
		if !seen[name] {
			r.Errorf("%s: the spec declares query parameter %s and the client cannot send it (add it, or record why not)", op.ID, name)
		}
	}
	// Path parameters.
	specPath := regexp.MustCompile(`\{([a-z_]+)\}`).FindAllStringSubmatch(op.Path, -1)
	if len(specPath) != len(op.PathParams) {
		r.Errorf("%s: %d path parameters in the path, %d in the client", op.ID, len(specPath), len(op.PathParams))
	}
	params, _ := so.Op["parameters"].([]any)
	for _, pp := range op.PathParams {
		found := false
		for _, p := range params {
			pm := resolve(doc, p)
			if pm == nil || str(pm["in"]) != "path" || str(pm["name"]) != pp.Name {
				continue
			}
			found = true
			schema := resolve(doc, pm["schema"])
			if schema == nil || str(schema["pattern"]) != pp.Pattern.String() {
				r.Errorf("%s: path parameter %s pattern %q in the spec, %q in the client", op.ID, pp.Name, str(sub(schema, "pattern")), pp.Pattern)
			}
		}
		if !found {
			r.Errorf("%s: path parameter %s is not declared in the spec", op.ID, pp.Name)
		}
	}
}

func checkStringSchema(r reporter, doc node, label string, schema node, p Param) {
	if ml, _ := intOf(schema["maxLength"]); ml != p.MaxLen {
		r.Errorf("%s: maxLength %d in the spec, %d in the client", label, ml, p.MaxLen)
	}
	if f := str(schema["format"]); f != p.Format {
		r.Errorf("%s: format %q in the spec, %q in the client", label, f, p.Format)
	}
	if en, ok := schema["enum"].([]any); ok {
		var specEnum []string
		for _, e := range en {
			specEnum = append(specEnum, str(e))
		}
		a, b := append([]string(nil), specEnum...), append([]string(nil), p.Enum...)
		sort.Strings(a)
		sort.Strings(b)
		if !reflect.DeepEqual(a, b) {
			r.Errorf("%s: enum %v in the spec, %v in the client", label, specEnum, p.Enum)
		}
	} else if len(p.Enum) > 0 {
		r.Errorf("%s: the client has an enum and the spec has none", label)
	}
	if pat := str(schema["pattern"]); pat != "" && (p.Pattern == nil || p.Pattern.String() != pat) {
		r.Errorf("%s: pattern %q in the spec, %v in the client", label, pat, p.Pattern)
	}
}

// checkItemSchema compares the item schema of an array parameter.
func checkItemSchema(r reporter, label string, items node, p Param) {
	if pat := str(items["pattern"]); pat != "" && (p.Pattern == nil || p.Pattern.String() != pat) {
		r.Errorf("%s: item pattern %q in the spec, %v in the client", label, pat, p.Pattern)
	}
	// An open enum in the spec (outcome): every listed value must pass the client pattern.
	if en, ok := items["enum"].([]any); ok && p.Pattern != nil {
		for _, e := range en {
			if !p.Pattern.MatchString(str(e)) {
				r.Errorf("%s: spec value %q does not match the client pattern %s", label, str(e), p.Pattern)
			}
		}
	}
	if str(items["pattern"]) == "" && items["enum"] == nil {
		r.Errorf("%s: the spec constrains neither the pattern nor the values of the items", label)
	}
}

// jsonName returns the JSON name of a struct field, or "" when it is not encoded.
func jsonName(f reflect.StructField) string {
	tag := f.Tag.Get("json")
	if tag == "-" || !f.IsExported() {
		return ""
	}
	name := strings.Split(tag, ",")[0]
	if name == "" {
		return f.Name
	}
	return name
}

// checkStruct compares a struct with an object schema: every json name must be a spec
// property, and every required property of the spec must be a field. It recurses into
// nested objects, arrays and maps.
func checkStruct(r reporter, doc node, label string, t reflect.Type, schema node) {
	for t.Kind() == reflect.Ptr {
		t = t.Elem()
	}
	schema = unwrap(doc, schema)
	if schema == nil {
		return
	}
	switch t.Kind() {
	case reflect.Slice:
		items := resolve(doc, schema["items"])
		if str(schema["type"]) != "array" || items == nil {
			r.Errorf("%s: a slice in the client and no array schema in the spec", label)
			return
		}
		checkStruct(r, doc, label+"[]", t.Elem(), items)
	case reflect.Map:
		ap := resolve(doc, schema["additionalProperties"])
		if str(schema["type"]) != "object" || ap == nil {
			r.Errorf("%s: a map in the client and no additionalProperties schema in the spec", label)
			return
		}
		checkStruct(r, doc, label+".*", t.Elem(), ap)
	case reflect.Struct:
		props, _ := schema["properties"].(node)
		if str(schema["type"]) != "object" || props == nil {
			r.Errorf("%s: a struct in the client and no object schema in the spec", label)
			return
		}
		fields := map[string]reflect.StructField{}
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			if n := jsonName(f); n != "" {
				fields[n] = f
			}
		}
		for n, f := range fields {
			ps, ok := props[n]
			if !ok {
				r.Errorf("%s: json property %q is not in the spec schema", label, n)
				continue
			}
			checkStruct(r, doc, label+"."+n, f.Type, resolve(doc, ps))
		}
		req, _ := schema["required"].([]any)
		for _, rq := range req {
			if _, ok := fields[str(rq)]; !ok {
				r.Errorf("%s: required property %q has no struct field", label, str(rq))
			}
		}
	case reflect.String:
		if s := unwrapType(doc, schema); s != "string" {
			r.Errorf("%s: string in the client, %q in the spec", label, s)
		}
	case reflect.Int, reflect.Int64:
		if s := unwrapType(doc, schema); s != "integer" {
			r.Errorf("%s: integer in the client, %q in the spec", label, s)
		}
	case reflect.Float64:
		if s := unwrapType(doc, schema); s != "number" && s != "integer" {
			r.Errorf("%s: number in the client, %q in the spec", label, s)
		}
	case reflect.Bool:
		if s := unwrapType(doc, schema); s != "boolean" {
			r.Errorf("%s: boolean in the client, %q in the spec", label, s)
		}
	}
}

// unwrap picks the object branch of allOf/oneOf wrappers (dora_metrics is oneOf object or null).
func unwrap(doc node, s node) node {
	if s == nil {
		return nil
	}
	if _, ok := s["type"]; ok || s["properties"] != nil {
		return s
	}
	for _, k := range []string{"oneOf", "allOf"} {
		list, _ := s[k].([]any)
		for _, e := range list {
			m := resolve(doc, e)
			if m != nil && str(m["type"]) != "null" {
				return unwrap(doc, m)
			}
		}
	}
	return s
}

func unwrapType(doc node, s node) string {
	if u := unwrap(doc, s); u != nil {
		return str(u["type"])
	}
	return ""
}

func clientMethodNames() []string {
	t := reflect.TypeFor[*Client]()
	var out []string
	for i := 0; i < t.NumMethod(); i++ {
		out = append(out, t.Method(i).Name)
	}
	return out
}

func TestConformsToOpenAPI(t *testing.T) {
	doc := loadSpec(t)
	c := &collector{}
	checkOperations(c, doc, Operations(), clientMethodNames(), responseTypes(), Method)
	for _, m := range c.msgs {
		t.Error(m)
	}
}

// The checks are only worth something if they notice a wrong spec or client. Each mutation
// below must produce at least one error.
func TestConformanceNoticesMutations(t *testing.T) {
	raw, err := os.ReadFile(specPath)
	if err != nil {
		t.Fatal(err)
	}
	type mut struct {
		name   string
		spec   func(s string) string             // doctors the spec text
		ops    func(ops []Operation) []Operation // doctors the client operation table
		types  func(m map[string]reflect.Type)   // doctors the response structs
		method string
		extra  []string // extra exported client methods
	}
	noSpec := func(s string) string { return s }
	noOps := func(o []Operation) []Operation { return o }
	noTypes := func(map[string]reflect.Type) {}
	replace := func(old, new string) func(string) string {
		return func(s string) string {
			if !strings.Contains(s, old) {
				t.Fatalf("mutation target %q not found in the spec", old)
			}
			return strings.Replace(s, old, new, 1)
		}
	}
	muts := []mut{
		{name: "renamed property", spec: replace("        narrative: { type: string, maxLength: 4096 }\n        matched_attributes:", "        narrativ: { type: string, maxLength: 4096 }\n        matched_attributes:")},
		{name: "new required property", spec: replace("required: [module, state, last_check]", "required: [module, state, last_check, owner]")},
		{name: "status flipped to planned", spec: replace("operationId: listActions\n      summary: List autonomous actions\n      description: Legacy equivalent `GET /api/actions?limit&since`.\n      x-status: built-legacy", "operationId: listActions\n      summary: List autonomous actions\n      description: Legacy equivalent `GET /api/actions?limit&since`.\n      x-status: planned")},
		{name: "scope widened to a write scope", spec: replace(`x-required-scopes: ["audit:read"]`, `x-required-scopes: ["actions:approve"]`)},
		{name: "page size max changed", spec: replace("schema: { type: integer, minimum: 1, maximum: 200, default: 50 }", "schema: { type: integer, minimum: 1, maximum: 100, default: 50 }")},
		{name: "path moved in the spec", spec: replace("  /v1/audit-entries:\n", "  /v1/audit-records:\n")},
		{name: "operation id renamed", spec: replace("operationId: getOllinAI", "operationId: getOllinAIv2")},
		{name: "new built GET route", spec: replace("  /v1/events:\n    get:\n      tags: [Events]", "  /v1/events:\n    get:\n      tags: [Events]\n      x-new: true")}, // placeholder, replaced below
		{name: "client path typo", ops: func(o []Operation) []Operation {
			o = append([]Operation(nil), o...)
			o[2].Path = "/v1/incident"
			return o
		}},
		{name: "client query param the spec lacks", ops: func(o []Operation) []Operation {
			o = append([]Operation(nil), o...)
			o[2].Params = append(append([]Param(nil), o[2].Params...), Param{Name: "force", Type: "string", MaxLen: 8})
			return o
		}},
		{name: "client drops a spec param", ops: func(o []Operation) []Operation {
			o = append([]Operation(nil), o...)
			o[2].Params = o[2].Params[:len(o[2].Params)-1]
			return o
		}},
		{name: "client missing an operation", ops: func(o []Operation) []Operation { return o[:len(o)-1] }},
		{name: "path pattern differs", ops: func(o []Operation) []Operation {
			o = append([]Operation(nil), o...)
			o[4].PathParams = []PathParam{{Name: "action_id", Pattern: regexp.MustCompile(`^.+$`)}}
			return o
		}},
		{name: "struct with an extra property", types: func(m map[string]reflect.Type) {
			m["getInfo"] = reflect.TypeOf(struct {
				Platform   string          `json:"platform"`
				Version    string          `json:"version"`
				Cluster    string          `json:"cluster"`
				Components map[string]bool `json:"components"`
				Secret     string          `json:"secret"`
			}{})
		}},
		{name: "struct missing a required property", types: func(m map[string]reflect.Type) {
			m["getInfo"] = reflect.TypeOf(struct {
				Platform string `json:"platform"`
			}{})
		}},
		{name: "struct with a wrong type", types: func(m map[string]reflect.Type) {
			m["getInfo"] = reflect.TypeOf(struct {
				Platform   int             `json:"platform"`
				Version    string          `json:"version"`
				Cluster    string          `json:"cluster"`
				Components map[string]bool `json:"components"`
			}{})
		}},
		{name: "a write verb on the client", method: "POST"},
		{name: "extra exported client method", extra: []string{"ApproveAction"}},
	}
	// Replace the placeholder: add a built-legacy GET route the client does not know.
	for i := range muts {
		if muts[i].name == "new built GET route" {
			muts[i].spec = replace("  /v1/events:\n    get:", "  /v1/widgets:\n    get:\n      operationId: listWidgets\n      x-status: built-legacy\n      x-required-scopes: [\"health:read\"]\n      responses: {}\n  /v1/events:\n    get:")
		}
	}

	for _, m := range muts {
		t.Run(m.name, func(t *testing.T) {
			spec, ops, types, method := noSpec, noOps, noTypes, Method
			if m.spec != nil {
				spec = m.spec
			}
			if m.ops != nil {
				ops = m.ops
			}
			if m.types != nil {
				types = m.types
			}
			if m.method != "" {
				method = m.method
			}
			doc := parseSpec(t, []byte(spec(string(raw))))
			tm := responseTypes()
			types(tm)
			methods := append(clientMethodNames(), m.extra...)
			c := &collector{}
			checkOperations(c, doc, ops(Operations()), methods, tm, method)
			if len(c.msgs) == 0 {
				t.Fatal("the conformance checks did not notice the mutation")
			}
		})
	}

	// And the unmutated inputs pass.
	c := &collector{}
	checkOperations(c, parseSpec(t, raw), Operations(), clientMethodNames(), responseTypes(), Method)
	if len(c.msgs) != 0 {
		t.Fatalf("unmutated spec reports errors: %v", c.msgs)
	}
}

func TestOperationTableIsGETOnly(t *testing.T) {
	if Method != "GET" {
		t.Fatalf("Method = %q", Method)
	}
	seen := map[string]bool{}
	for _, op := range Operations() {
		if seen[op.ID] {
			t.Fatalf("duplicate operation %s", op.ID)
		}
		seen[op.ID] = true
	}
	if len(seen) != 7 {
		t.Fatalf("%d operations, want 7", len(seen))
	}
}
