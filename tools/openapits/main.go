// Command openapits reads api/openapi/titanops-v1.yaml and writes the TypeScript types and the typed
// operation table that the dashboard client uses (dashboard/src/api/generated/titanops-v1.ts).
//
// It handles only the keywords that the spec uses today and FAILS, naming the keyword and its JSON
// pointer, on any other keyword in a schema, parameter or operation it has to read. A new keyword
// therefore cannot be dropped silently: either the generator learns it or the spec changes.
//
// Only operations marked `x-status: built-legacy` are generated. Planned operations are left out.
// The generator does not validate responses at run time and does not enforce schema constraints
// (pattern, minimum, maxLength...): the gateway enforces them. Path parameter patterns are copied into
// the operation table so that the client can refuse an obviously wrong id before sending it.
//
// Usage: openapits -spec api/openapi/titanops-v1.yaml -out dashboard/src/api/generated/titanops-v1.ts
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

const builtStatus = "built-legacy"

func main() {
	spec := flag.String("spec", "", "path to the OpenAPI YAML file")
	out := flag.String("out", "", "path of the TypeScript file to write (- for standard output)")
	flag.Parse()
	if *spec == "" || *out == "" {
		fmt.Fprintln(os.Stderr, "usage: openapits -spec <openapi.yaml> -out <file.ts>")
		os.Exit(2)
	}
	data, err := os.ReadFile(*spec)
	if err != nil {
		fmt.Fprintln(os.Stderr, "openapits:", err)
		os.Exit(1)
	}
	res, err := Generate(data)
	if err != nil {
		fmt.Fprintln(os.Stderr, "openapits:", err)
		os.Exit(1)
	}
	if *out == "-" {
		_, _ = os.Stdout.Write(res)
		return
	}
	if err := os.MkdirAll(filepath.Dir(*out), 0o755); err != nil {
		fmt.Fprintln(os.Stderr, "openapits:", err)
		os.Exit(1)
	}
	if err := os.WriteFile(*out, res, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "openapits:", err)
		os.Exit(1)
	}
}

// node is an ordered, alias-free view of a YAML document.
type node struct {
	kind  byte // 'm' mapping, 'a' sequence, 's' scalar
	keys  []string
	m     map[string]*node
	items []*node
	val   string
	tag   string // !!str, !!int, !!bool, !!float, !!null
}

func convert(y *yaml.Node) (*node, error) {
	switch y.Kind {
	case yaml.DocumentNode:
		if len(y.Content) != 1 {
			return nil, errors.New("empty YAML document")
		}
		return convert(y.Content[0])
	case yaml.AliasNode:
		return convert(y.Alias)
	case yaml.ScalarNode:
		return &node{kind: 's', val: y.Value, tag: y.ShortTag()}, nil
	case yaml.SequenceNode:
		n := &node{kind: 'a'}
		for _, c := range y.Content {
			cn, err := convert(c)
			if err != nil {
				return nil, err
			}
			n.items = append(n.items, cn)
		}
		return n, nil
	case yaml.MappingNode:
		n := &node{kind: 'm', m: map[string]*node{}}
		for i := 0; i+1 < len(y.Content); i += 2 {
			k := y.Content[i].Value
			if k == "<<" {
				return nil, errors.New("YAML merge keys are not supported")
			}
			if _, dup := n.m[k]; dup {
				return nil, fmt.Errorf("duplicate key %q", k)
			}
			v, err := convert(y.Content[i+1])
			if err != nil {
				return nil, err
			}
			n.keys = append(n.keys, k)
			n.m[k] = v
		}
		return n, nil
	}
	return nil, fmt.Errorf("unsupported YAML node kind %d", y.Kind)
}

func (n *node) get(k string) *node {
	if n == nil || n.kind != 'm' {
		return nil
	}
	return n.m[k]
}

func (n *node) str(k string) string {
	c := n.get(k)
	if c == nil || c.kind != 's' {
		return ""
	}
	return c.val
}

func (n *node) isTrue(k string) bool {
	c := n.get(k)
	return c != nil && c.kind == 's' && c.tag == "!!bool" && c.val == "true"
}

func ptrJoin(ptr, k string) string {
	k = strings.ReplaceAll(strings.ReplaceAll(k, "~", "~0"), "/", "~1")
	return ptr + "/" + k
}

// only fails when the mapping has a key outside the allowed list.
func (n *node) only(ptr string, allowed ...string) error {
	if n.kind != 'm' {
		return fmt.Errorf("%s: expected a mapping", ptr)
	}
	for _, k := range n.keys {
		ok := false
		for _, a := range allowed {
			if a == k {
				ok = true
				break
			}
		}
		if !ok {
			return fmt.Errorf("unsupported keyword %q at %s", k, ptrJoin(ptr, k))
		}
	}
	return nil
}

var schemaKeys = []string{
	"type", "enum", "const", "x-open-enum", "$ref", "allOf", "oneOf", "properties", "required",
	"additionalProperties", "items", "description", "format", "pattern", "minimum", "maximum",
	"minLength", "maxLength", "maxItems", "maxProperties", "default", "examples", "x-status",
}

const schemaRefPrefix = "#/components/schemas/"
const paramRefPrefix = "#/components/parameters/"

type gen struct {
	root    *node
	schemas *node
	params  *node
	need    map[string]bool
	queue   []string
}

type param struct {
	name     string
	in       string
	required bool
	schema   *node
	ptr      string
}

type operation struct {
	id          string
	summary     string
	method      string
	path        string
	scopes      []string
	pathParams  []param
	query       []param
	idemp       string // required | optional | none
	ifMatch     string // required | optional | none
	ifNoneMatch bool
	body        *node
	bodyPtr     string
	bodyReq     bool
	resp        *node
	respPtr     string
	etag        bool
	notModified bool
}

// Generate returns the TypeScript source for the given OpenAPI document.
func Generate(spec []byte) ([]byte, error) {
	var y yaml.Node
	if err := yaml.Unmarshal(spec, &y); err != nil {
		return nil, fmt.Errorf("parse spec: %w", err)
	}
	root, err := convert(&y)
	if err != nil {
		return nil, fmt.Errorf("parse spec: %w", err)
	}
	if !strings.HasPrefix(root.str("openapi"), "3.1") {
		return nil, fmt.Errorf("openapi version %q is not supported (need 3.1.x)", root.str("openapi"))
	}
	g := &gen{
		root:    root,
		schemas: root.get("components").get("schemas"),
		params:  root.get("components").get("parameters"),
		need:    map[string]bool{},
	}
	if g.schemas == nil || root.get("paths") == nil {
		return nil, errors.New("spec has no paths or components.schemas")
	}
	ops, err := g.operations()
	if err != nil {
		return nil, err
	}
	if len(ops) == 0 {
		return nil, fmt.Errorf("no operation has x-status: %s", builtStatus)
	}

	// Render the types each operation needs (this also queues the schemas they reference).
	type opTypes struct{ query, path, body, resp string }
	types := make([]opTypes, len(ops))
	for i, op := range ops {
		var t opTypes
		if t.query, err = g.paramObject(op.query, true); err != nil {
			return nil, err
		}
		if t.path, err = g.paramObject(op.pathParams, false); err != nil {
			return nil, err
		}
		t.body = "never"
		if op.body != nil {
			if t.body, err = g.typeOf(op.body, op.bodyPtr, 1); err != nil {
				return nil, err
			}
		}
		if t.resp, err = g.typeOf(op.resp, op.respPtr, 1); err != nil {
			return nil, err
		}
		types[i] = t
	}
	if err := g.require("Problem", "#/components/schemas"); err != nil {
		return nil, err
	}

	decls := map[string]string{}
	for len(g.queue) > 0 {
		name := g.queue[0]
		g.queue = g.queue[1:]
		d, err := g.declare(name)
		if err != nil {
			return nil, err
		}
		decls[name] = d
	}

	sum := sha256.Sum256(spec)
	var b bytes.Buffer
	b.WriteString("// Code generated by tools/openapits from api/openapi/titanops-v1.yaml. DO NOT EDIT.\n")
	b.WriteString("// Spec SHA-256: " + hex.EncodeToString(sum[:]) + "\n")
	b.WriteString("// Regenerate with scripts/gen-dashboard-client.sh. Only x-status: " + builtStatus + " operations are included.\n\n")

	names := make([]string, 0, len(decls))
	for n := range decls {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		b.WriteString(decls[n])
		b.WriteString("\n")
	}

	b.WriteString("/** Operation table. Paths start with /v1. */\n")
	b.WriteString("export const operations = {\n")
	for _, op := range ops {
		if op.summary != "" {
			b.WriteString("  /** " + sanitizeDoc(op.summary) + " */\n")
		}
		b.WriteString("  " + op.id + ": {\n")
		b.WriteString("    method: " + tsString(op.method) + ",\n")
		b.WriteString("    path: " + tsString(op.path) + ",\n")
		sc := make([]string, len(op.scopes))
		for i, s := range op.scopes {
			sc[i] = tsString(s)
		}
		b.WriteString("    scopes: [" + strings.Join(sc, ", ") + "],\n")
		b.WriteString("    pathParams: ")
		pp := make([]string, 0, len(op.pathParams))
		for _, p := range op.pathParams {
			pat, err := g.pattern(p.schema, p.ptr)
			if err != nil {
				return nil, err
			}
			if pat != "" {
				pp = append(pp, p.name+": { pattern: "+tsString(pat)+" }")
			} else {
				pp = append(pp, p.name+": {}")
			}
		}
		b.WriteString(braces(pp) + ",\n")
		b.WriteString("    query: ")
		qq := make([]string, 0, len(op.query))
		for _, p := range op.query {
			kind, isArr, err := g.queryKind(p)
			if err != nil {
				return nil, err
			}
			s := p.name + ": { type: " + tsString(kind)
			if isArr {
				s += ", array: true"
			}
			qq = append(qq, s+" }")
		}
		b.WriteString(braces(qq) + ",\n")
		b.WriteString("    idempotencyKey: " + tsString(op.idemp) + ",\n")
		b.WriteString("    ifMatch: " + tsString(op.ifMatch) + ",\n")
		fmt.Fprintf(&b, "    ifNoneMatch: %t,\n", op.ifNoneMatch)
		paginated := false
		hasSize, hasCursor := false, false
		for _, p := range op.query {
			hasSize = hasSize || p.name == "page_size"
			hasCursor = hasCursor || p.name == "cursor"
		}
		paginated = hasSize && hasCursor
		fmt.Fprintf(&b, "    paginated: %t,\n", paginated)
		fmt.Fprintf(&b, "    hasBody: %t,\n", op.body != nil)
		fmt.Fprintf(&b, "    etag: %t,\n", op.etag)
		fmt.Fprintf(&b, "    notModified: %t,\n", op.notModified)
		b.WriteString("  },\n")
	}
	b.WriteString("} as const;\n\n")
	b.WriteString("export type OperationId = keyof typeof operations;\n\n")

	emitMap := func(name, doc string, pick func(opTypes) string) {
		b.WriteString("/** " + doc + " */\n")
		b.WriteString("export interface " + name + " {\n")
		for i, op := range ops {
			b.WriteString("  " + op.id + ": " + pick(types[i]) + ";\n")
		}
		b.WriteString("}\n\n")
	}
	emitMap("OperationQueryMap", "Query parameters of each operation.", func(t opTypes) string { return t.query })
	emitMap("OperationPathParamsMap", "Path parameters of each operation.", func(t opTypes) string { return t.path })
	emitMap("OperationBodyMap", "JSON request body of each operation (never when it has none).", func(t opTypes) string { return t.body })
	emitMap("OperationResponseMap", "The 200 JSON response body of each operation.", func(t opTypes) string { return t.resp })
	b.WriteString("export type OperationQuery<Op extends OperationId> = OperationQueryMap[Op];\n")
	b.WriteString("export type OperationPathParams<Op extends OperationId> = OperationPathParamsMap[Op];\n")
	b.WriteString("export type OperationBody<Op extends OperationId> = OperationBodyMap[Op];\n")
	b.WriteString("export type OperationResponse<Op extends OperationId> = OperationResponseMap[Op];\n")
	return b.Bytes(), nil
}

var methodOrder = []string{"get", "put", "post", "delete", "options", "head", "patch", "trace"}
var placeholder = regexp.MustCompile(`\{([^}]+)\}`)
var identRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func (g *gen) operations() ([]operation, error) {
	var ops []operation
	paths := g.root.get("paths")
	for _, p := range paths.keys {
		pi := paths.m[p]
		pptr := ptrJoin("#/paths", p)
		for _, k := range pi.keys {
			isMethod := false
			for _, m := range methodOrder {
				if k == m {
					isMethod = true
				}
			}
			if !isMethod {
				return nil, fmt.Errorf("unsupported keyword %q at %s", k, ptrJoin(pptr, k))
			}
		}
		for _, m := range pi.keys {
			on := pi.m[m]
			optr := ptrJoin(pptr, m)
			st := on.str("x-status")
			if st == "" {
				return nil, fmt.Errorf("%s: operation has no x-status", optr)
			}
			if st != builtStatus {
				continue
			}
			op, err := g.operation(strings.ToUpper(m), p, on, optr)
			if err != nil {
				return nil, err
			}
			ops = append(ops, op)
		}
	}
	return ops, nil
}

func (g *gen) operation(method, path string, on *node, ptr string) (operation, error) {
	op := operation{method: method, path: path, idemp: "none", ifMatch: "none"}
	if err := on.only(ptr, "tags", "operationId", "summary", "description", "x-status",
		"x-required-scopes", "parameters", "requestBody", "responses", "security"); err != nil {
		return op, err
	}
	op.id = on.str("operationId")
	if !identRe.MatchString(op.id) {
		return op, fmt.Errorf("%s: operationId %q is not an identifier", ptr, op.id)
	}
	op.summary = on.str("summary")
	sc := on.get("x-required-scopes")
	if sc == nil || sc.kind != 'a' || len(sc.items) == 0 {
		return op, fmt.Errorf("%s: x-required-scopes is required on built operations", ptr)
	}
	for _, s := range sc.items {
		op.scopes = append(op.scopes, s.val)
	}

	if pl := on.get("parameters"); pl != nil {
		for i, pn := range pl.items {
			pptr := fmt.Sprintf("%s/parameters/%d", ptr, i)
			if r := pn.str("$ref"); r != "" {
				if err := pn.only(pptr, "$ref"); err != nil {
					return op, err
				}
				if !strings.HasPrefix(r, paramRefPrefix) {
					return op, fmt.Errorf("%s: unsupported $ref %q", pptr, r)
				}
				name := strings.TrimPrefix(r, paramRefPrefix)
				pn = g.params.get(name)
				if pn == nil {
					return op, fmt.Errorf("%s: unknown parameter %q", pptr, name)
				}
				pptr = ptrJoin("#/components/parameters", name)
			}
			if err := pn.only(pptr, "name", "in", "description", "required", "schema", "style", "explode"); err != nil {
				return op, err
			}
			p := param{name: pn.str("name"), in: pn.str("in"), required: pn.isTrue("required"), schema: pn.get("schema"), ptr: ptrJoin(pptr, "schema")}
			if p.schema == nil {
				return op, fmt.Errorf("%s: parameter has no schema", pptr)
			}
			if st := pn.str("style"); st != "" && st != "form" {
				return op, fmt.Errorf("%s: parameter style %q is not supported", pptr, st)
			}
			if e := pn.get("explode"); e != nil && !pn.isTrue("explode") {
				return op, fmt.Errorf("%s: explode: false is not supported", pptr)
			}
			switch p.in {
			case "path":
				if !p.required {
					return op, fmt.Errorf("%s: path parameter must be required", pptr)
				}
				op.pathParams = append(op.pathParams, p)
			case "query":
				op.query = append(op.query, p)
			case "header":
				req := "optional"
				if p.required {
					req = "required"
				}
				switch p.name {
				case "Idempotency-Key":
					op.idemp = req
				case "If-Match":
					op.ifMatch = req
				case "If-None-Match":
					op.ifNoneMatch = true
				default:
					return op, fmt.Errorf("%s: header parameter %q is not supported", pptr, p.name)
				}
			default:
				return op, fmt.Errorf("%s: parameter location %q is not supported", pptr, p.in)
			}
		}
	}
	// Path placeholders and path parameters must match one to one.
	var holders []string
	for _, m := range placeholder.FindAllStringSubmatch(path, -1) {
		holders = append(holders, m[1])
	}
	if len(holders) != len(op.pathParams) {
		return op, fmt.Errorf("%s: path %q has %d placeholders and %d path parameters", ptr, path, len(holders), len(op.pathParams))
	}
	ordered := make([]param, 0, len(holders))
	for _, h := range holders {
		found := false
		for _, p := range op.pathParams {
			if p.name == h {
				ordered = append(ordered, p)
				found = true
			}
		}
		if !found {
			return op, fmt.Errorf("%s: placeholder {%s} has no path parameter", ptr, h)
		}
	}
	op.pathParams = ordered

	if rb := on.get("requestBody"); rb != nil {
		rptr := ptrJoin(ptr, "requestBody")
		if err := rb.only(rptr, "required", "content"); err != nil {
			return op, err
		}
		op.bodyReq = rb.isTrue("required")
		ct := rb.get("content")
		if ct == nil || len(ct.keys) != 1 || ct.keys[0] != "application/json" {
			return op, fmt.Errorf("%s: only an application/json request body is supported", rptr)
		}
		mt := ct.m["application/json"]
		cptr := ptrJoin(ptrJoin(rptr, "content"), "application/json")
		if err := mt.only(cptr, "schema"); err != nil {
			return op, err
		}
		op.body = mt.get("schema")
		op.bodyPtr = ptrJoin(cptr, "schema")
		if op.body == nil {
			return op, fmt.Errorf("%s: request body has no schema", cptr)
		}
	}

	resps := on.get("responses")
	if resps == nil {
		return op, fmt.Errorf("%s: no responses", ptr)
	}
	op.notModified = resps.get("304") != nil
	r200 := resps.get("200")
	rptr := ptrJoin(ptrJoin(ptr, "responses"), "200")
	if r200 == nil {
		return op, fmt.Errorf("%s: built operation has no 200 response", ptr)
	}
	if err := r200.only(rptr, "description", "headers", "content"); err != nil {
		return op, err
	}
	if h := r200.get("headers"); h != nil {
		op.etag = h.get("ETag") != nil
	}
	ct := r200.get("content")
	if ct == nil || ct.get("application/json") == nil {
		return op, fmt.Errorf("%s: 200 response needs application/json content", rptr)
	}
	cptr := ptrJoin(ptrJoin(rptr, "content"), "application/json")
	if err := ct.m["application/json"].only(cptr, "schema"); err != nil {
		return op, err
	}
	op.resp = ct.m["application/json"].get("schema")
	op.respPtr = ptrJoin(cptr, "schema")
	if op.resp == nil {
		return op, fmt.Errorf("%s: 200 response has no schema", cptr)
	}
	return op, nil
}

// resolve follows a single $ref to a component schema and returns it with its pointer.
func (g *gen) resolve(n *node, ptr string) (*node, string, error) {
	for i := 0; n.get("$ref") != nil; i++ {
		if i > 8 {
			return nil, "", fmt.Errorf("%s: $ref chain too long", ptr)
		}
		r := n.str("$ref")
		if !strings.HasPrefix(r, schemaRefPrefix) {
			return nil, "", fmt.Errorf("%s: unsupported $ref %q", ptr, r)
		}
		name := strings.TrimPrefix(r, schemaRefPrefix)
		t := g.schemas.get(name)
		if t == nil {
			return nil, "", fmt.Errorf("%s: unknown schema %q", ptr, name)
		}
		n, ptr = t, ptrJoin("#/components/schemas", name)
	}
	return n, ptr, nil
}

func (g *gen) pattern(n *node, ptr string) (string, error) {
	t, _, err := g.resolve(n, ptr)
	if err != nil {
		return "", err
	}
	return t.str("pattern"), nil
}

// queryKind returns the scalar kind ("string", "integer", "number", "boolean") of a query parameter.
func (g *gen) queryKind(p param) (kind string, isArray bool, err error) {
	t, ptr, err := g.resolve(p.schema, p.ptr)
	if err != nil {
		return "", false, err
	}
	if t.str("type") == "array" {
		isArray = true
		it := t.get("items")
		if it == nil {
			return "", false, fmt.Errorf("%s: array without items", ptr)
		}
		t, ptr, err = g.resolve(it, ptrJoin(ptr, "items"))
		if err != nil {
			return "", false, err
		}
	}
	switch k := t.str("type"); k {
	case "string", "integer", "number", "boolean":
		return k, isArray, nil
	default:
		return "", false, fmt.Errorf("%s: query parameter %q has unsupported type %q", ptr, p.name, k)
	}
}

// paramObject renders `{ a?: T; b: U }` for query or path parameters.
func (g *gen) paramObject(ps []param, optionalByDefault bool) (string, error) {
	if len(ps) == 0 {
		return "Record<string, never>", nil
	}
	var b strings.Builder
	b.WriteString("{\n")
	for _, p := range ps {
		t, err := g.typeOf(p.schema, p.ptr, 2)
		if err != nil {
			return "", err
		}
		opt := ""
		if !p.required && optionalByDefault {
			opt = "?"
		}
		b.WriteString("    " + propName(p.name) + opt + ": " + t + ";\n")
	}
	b.WriteString("  }")
	return b.String(), nil
}

func (g *gen) require(name, ptr string) error {
	if g.schemas.get(name) == nil {
		return fmt.Errorf("%s: unknown schema %q", ptr, name)
	}
	if !g.need[name] {
		g.need[name] = true
		g.queue = append(g.queue, name)
	}
	return nil
}

// declare renders one named schema.
func (g *gen) declare(name string) (string, error) {
	n := g.schemas.get(name)
	ptr := ptrJoin("#/components/schemas", name)
	if !identRe.MatchString(name) {
		return "", fmt.Errorf("%s: schema name is not an identifier", ptr)
	}
	if err := n.only(ptr, schemaKeys...); err != nil {
		return "", err
	}
	doc := docComment(n, "")
	if n.get("properties") != nil && n.str("type") == "object" && n.get("$ref") == nil {
		body, err := g.objectBody(n, ptr, 0)
		if err != nil {
			return "", err
		}
		return doc + "export interface " + name + " " + body + "\n", nil
	}
	t, err := g.typeOf(n, ptr, 0)
	if err != nil {
		return "", err
	}
	return doc + "export type " + name + " = " + t + ";\n", nil
}

func (g *gen) typeOf(n *node, ptr string, depth int) (string, error) {
	if n.kind != 'm' {
		return "", fmt.Errorf("%s: expected a schema object", ptr)
	}
	if err := n.only(ptr, schemaKeys...); err != nil {
		return "", err
	}
	if r := n.str("$ref"); r != "" {
		if err := n.only(ptr, "$ref", "description"); err != nil {
			return "", err
		}
		if !strings.HasPrefix(r, schemaRefPrefix) {
			return "", fmt.Errorf("%s: unsupported $ref %q", ptr, r)
		}
		name := strings.TrimPrefix(r, schemaRefPrefix)
		if err := g.require(name, ptr); err != nil {
			return "", err
		}
		return name, nil
	}
	if al := n.get("allOf"); al != nil {
		if err := n.only(ptr, "allOf", "description"); err != nil {
			return "", err
		}
		if al.kind != 'a' || len(al.items) != 1 || al.items[0].get("$ref") == nil {
			return "", fmt.Errorf("%s: allOf supports exactly one $ref (plus a description)", ptrJoin(ptr, "allOf"))
		}
		return g.typeOf(al.items[0], ptr+"/allOf/0", depth)
	}
	if one := n.get("oneOf"); one != nil {
		if err := n.only(ptr, "oneOf", "description"); err != nil {
			return "", err
		}
		if one.kind != 'a' || len(one.items) < 2 {
			return "", fmt.Errorf("%s: oneOf needs at least two members", ptrJoin(ptr, "oneOf"))
		}
		var parts []string
		for i, m := range one.items {
			t, err := g.typeOf(m, fmt.Sprintf("%s/oneOf/%d", ptr, i), depth)
			if err != nil {
				return "", err
			}
			parts = append(parts, t)
		}
		return strings.Join(parts, " | "), nil
	}
	if en := n.get("enum"); en != nil {
		if en.kind != 'a' || len(en.items) == 0 {
			return "", fmt.Errorf("%s: enum must be a non-empty list", ptrJoin(ptr, "enum"))
		}
		var parts []string
		for i, e := range en.items {
			l, err := literal(e, fmt.Sprintf("%s/enum/%d", ptr, i))
			if err != nil {
				return "", err
			}
			parts = append(parts, l)
		}
		if n.isTrue("x-open-enum") {
			if n.str("type") != "string" {
				return "", fmt.Errorf("%s: x-open-enum is only supported on string enums", ptr)
			}
			parts = append(parts, "(string & {})")
		}
		return strings.Join(parts, " | "), nil
	}
	if c := n.get("const"); c != nil {
		return literal(c, ptrJoin(ptr, "const"))
	}
	switch t := n.str("type"); t {
	case "string":
		return "string", nil
	case "integer", "number":
		return "number", nil
	case "boolean":
		return "boolean", nil
	case "null":
		return "null", nil
	case "array":
		it := n.get("items")
		if it == nil {
			return "", fmt.Errorf("%s: array without items", ptr)
		}
		et, err := g.typeOf(it, ptrJoin(ptr, "items"), depth)
		if err != nil {
			return "", err
		}
		return "Array<" + et + ">", nil
	case "object":
		return g.objectBody(n, ptr, depth)
	default:
		return "", fmt.Errorf("%s: schema has no supported type (type %q)", ptr, t)
	}
}

func (g *gen) objectBody(n *node, ptr string, depth int) (string, error) {
	props := n.get("properties")
	ap := n.get("additionalProperties")
	req := map[string]bool{}
	if r := n.get("required"); r != nil {
		for _, it := range r.items {
			req[it.val] = true
		}
	}
	if props == nil {
		switch {
		case ap == nil || (ap.kind == 's' && ap.val == "false"):
			return "Record<string, never>", nil
		case ap.kind == 's' && ap.val == "true":
			return "Record<string, unknown>", nil
		default:
			t, err := g.typeOf(ap, ptrJoin(ptr, "additionalProperties"), depth)
			if err != nil {
				return "", err
			}
			return "{ [key: string]: " + t + " }", nil
		}
	}
	for k := range req {
		if props.get(k) == nil {
			return "", fmt.Errorf("%s: required property %q is not declared", ptrJoin(ptr, "required"), k)
		}
	}
	ind := strings.Repeat("  ", depth+1)
	var b strings.Builder
	b.WriteString("{\n")
	for _, k := range props.keys {
		pn := props.m[k]
		pptr := ptrJoin(ptrJoin(ptr, "properties"), k)
		t, err := g.typeOf(pn, pptr, depth+1)
		if err != nil {
			return "", err
		}
		b.WriteString(docComment(pn, ind))
		opt := "?"
		if req[k] {
			opt = ""
		}
		b.WriteString(ind + propName(k) + opt + ": " + t + ";\n")
	}
	if ap != nil {
		switch {
		case ap.kind == 's' && ap.val == "true":
			b.WriteString(ind + "[key: string]: unknown;\n")
		case ap.kind == 's' && ap.val == "false":
		default:
			return "", fmt.Errorf("%s: additionalProperties with a schema next to properties is not supported", ptrJoin(ptr, "additionalProperties"))
		}
	}
	b.WriteString(strings.Repeat("  ", depth) + "}")
	return b.String(), nil
}

func literal(n *node, ptr string) (string, error) {
	if n.kind != 's' {
		return "", fmt.Errorf("%s: literal must be a scalar", ptr)
	}
	switch n.tag {
	case "!!str":
		return tsString(n.val), nil
	case "!!int", "!!bool":
		return n.val, nil
	}
	return "", fmt.Errorf("%s: unsupported literal %q (%s)", ptr, n.val, n.tag)
}

func braces(parts []string) string {
	if len(parts) == 0 {
		return "{}"
	}
	return "{ " + strings.Join(parts, ", ") + " }"
}

func tsString(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `'`, `\'`, "\n", `\n`, "\r", `\r`)
	return "'" + r.Replace(s) + "'"
}

func propName(k string) string {
	if identRe.MatchString(k) {
		return k
	}
	return tsString(k)
}

func sanitizeDoc(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	return strings.ReplaceAll(s, "*/", "*\\/")
}

// docComment renders the first paragraph of the description as a JSDoc comment. A description that
// starts with the planned marker also gets an @planned tag. It returns "" without a description.
func docComment(n *node, indent string) string {
	d := strings.TrimSpace(n.str("description"))
	if d == "" {
		return ""
	}
	first := strings.SplitN(strings.ReplaceAll(d, "\r\n", "\n"), "\n\n", 2)[0]
	text := sanitizeDoc(first)
	if strings.HasPrefix(d, "⚪ Planned") {
		return indent + "/**\n" + indent + " * " + text + "\n" + indent + " * @planned\n" + indent + " */\n"
	}
	return indent + "/** " + text + " */\n"
}
