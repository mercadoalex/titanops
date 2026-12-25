package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

const head = `openapi: 3.1.0
info: { title: t, version: "1" }
paths:
  /v1/things:
    get:
      operationId: listThings
      x-status: built-legacy
      x-required-scopes: ["things:read"]
      responses:
        "200":
          description: ok
          content:
            application/json:
              schema: { $ref: "#/components/schemas/Thing" }
  /v1/planned:
    get:
      operationId: plannedThing
      x-status: planned
      x-required-scopes: ["things:read"]
      responses:
        "200":
          description: ok
          content:
            application/json:
              schema: { $ref: "#/components/schemas/NeverUsed" }
components:
  schemas:
    Problem: { type: object, required: [code], properties: { code: { type: string } } }
    NeverUsed: { type: object, properties: { x: { type: string } } }
`

func render(t *testing.T, thing string) (string, error) {
	t.Helper()
	out, err := Generate([]byte(head + "    Thing:\n" + indent(thing)))
	return string(out), err
}

func indent(s string) string {
	var b strings.Builder
	for _, l := range strings.Split(strings.Trim(s, "\n"), "\n") {
		b.WriteString("      " + l + "\n")
	}
	return b.String()
}

func TestUnknownKeywordFails(t *testing.T) {
	_, err := render(t, "type: object\nproperties:\n  a: { type: string, nullable: true }\n")
	if err == nil || !strings.Contains(err.Error(), `"nullable"`) || !strings.Contains(err.Error(), "#/components/schemas/Thing/properties/a/nullable") {
		t.Fatalf("want an error naming the keyword and pointer, got %v", err)
	}
	_, err = render(t, "type: object\nproperties:\n  a: { anyOf: [{ type: string }] }\n")
	if err == nil || !strings.Contains(err.Error(), `"anyOf"`) {
		t.Fatalf("anyOf must fail, got %v", err)
	}
}

func TestUnknownKeywordOnNamedObjectFails(t *testing.T) {
	_, err := render(t, "type: object\nx-foo: 1\nproperties:\n  a: { type: string }\n")
	if err == nil || !strings.Contains(err.Error(), `"x-foo"`) {
		t.Fatalf("unknown keyword on a named object schema must fail, got %v", err)
	}
}

func TestUnreachableSchemaIsNotChecked(t *testing.T) {
	spec := strings.Replace(head, "NeverUsed: { type: object,", "NeverUsed: { type: object, nullable: true,", 1)
	out, err := Generate([]byte(spec + "    Thing: { type: string }\n"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "NeverUsed") {
		t.Fatal("unreachable schema must not be generated")
	}
}

func TestPlannedOperationExcluded(t *testing.T) {
	out, err := render(t, "type: string\n")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "listThings: {") || strings.Contains(out, "plannedThing") {
		t.Fatalf("planned operation must be left out:\n%s", out)
	}
}

func TestMissingStatusFails(t *testing.T) {
	spec := strings.Replace(head, "      x-status: planned\n", "", 1)
	if _, err := Generate([]byte(spec + "    Thing: { type: string }\n")); err == nil || !strings.Contains(err.Error(), "x-status") {
		t.Fatalf("an operation without x-status must fail, got %v", err)
	}
}

func TestOpenAndClosedEnum(t *testing.T) {
	out, err := render(t, "type: object\nproperties:\n  a: { type: string, enum: [x, y] }\n  b: { type: string, x-open-enum: true, enum: [x, y] }\n  c: { type: string, x-open-enum: false, enum: [z] }\n")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"a?: 'x' | 'y';", "b?: 'x' | 'y' | (string & {});", "c?: 'z';"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

func TestRequiredAndOptional(t *testing.T) {
	out, err := render(t, "type: object\nrequired: [a]\nproperties:\n  a: { type: integer }\n  b: { type: boolean }\n")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "  a: number;") || !strings.Contains(out, "  b?: boolean;") {
		t.Fatalf("required/optional wrong:\n%s", out)
	}
	if _, err := render(t, "type: object\nrequired: [ghost]\nproperties:\n  a: { type: integer }\n"); err == nil {
		t.Fatal("a required property that is not declared must fail")
	}
}

func TestOneOfWithNull(t *testing.T) {
	out, err := render(t, "type: object\nproperties:\n  d:\n    oneOf:\n      - { $ref: \"#/components/schemas/Problem\" }\n      - { type: \"null\" }\n")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "d?: Problem | null;") {
		t.Fatalf("oneOf with null wrong:\n%s", out)
	}
}

func TestAllOfSingleRefAndPlannedMarker(t *testing.T) {
	out, err := render(t, "type: object\nproperties:\n  t:\n    allOf: [{ $ref: \"#/components/schemas/Problem\" }]\n    description: \"⚪ Planned (F9). Later.\"\n")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "@planned") || !strings.Contains(out, "t?: Problem;") {
		t.Fatalf("allOf or planned marker wrong:\n%s", out)
	}
	if _, err := render(t, "type: object\nproperties:\n  t:\n    allOf: [{ $ref: \"#/components/schemas/Problem\" }, { type: string }]\n"); err == nil {
		t.Fatal("allOf with two members must fail")
	}
}

func TestDocCommentCannotCloseComment(t *testing.T) {
	out, err := render(t, "type: string\ndescription: \"evil */ export const x = 1;\"\n")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "evil */") {
		t.Fatalf("description closed the comment:\n%s", out)
	}
}

func TestDeterministic(t *testing.T) {
	a, err := render(t, "type: string\n")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := render(t, "type: string\n")
	if a != b || strings.Contains(a, "\r") {
		t.Fatal("output must be deterministic with LF endings")
	}
}

func TestUnsupportedParameterKeywordFails(t *testing.T) {
	spec := strings.Replace(head, "      responses:\n        \"200\":", "      parameters:\n        - { name: q, in: query, deprecated: true, schema: { type: string } }\n      responses:\n        \"200\":", 1)
	if _, err := Generate([]byte(spec + "    Thing: { type: string }\n")); err == nil || !strings.Contains(err.Error(), `"deprecated"`) {
		t.Fatalf("unsupported parameter keyword must fail, got %v", err)
	}
}

// TestCommittedFileIsCurrent fails when the committed generated client does not match the spec.
func TestCommittedFileIsCurrent(t *testing.T) {
	spec, err := os.ReadFile("../../api/openapi/titanops-v1.yaml")
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile("../../dashboard/src/api/generated/titanops-v1.ts")
	if err != nil {
		t.Fatal(err)
	}
	got, err := Generate(spec)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("generated client is out of date: run scripts/gen-dashboard-client.sh")
	}
	for _, id := range []string{"proposeAction", "undoAction", "getAction:", "getIncident", "listEvents", "getEvent", "getLivez", "getReadyz"} {
		if strings.Contains(string(got), id) {
			t.Errorf("planned operation %s leaked into the generated client", id)
		}
	}
}
