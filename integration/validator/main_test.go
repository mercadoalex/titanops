package main

import (
	"os"
	"strings"
	"testing"
)

const sha = "0123456789abcdef0123456789abcdef01234567"

func valid() string {
	return `
schema: 1
modules:
  - name: alpha
    kind: module
    repo: me/alpha
    ref: ` + sha + `
    branch: main
    toolchain: go
    go-version-file: go.mod
    commands: [go build ./...]
    gate: true
`
}

func TestRealRegistryIsValid(t *testing.T) {
	data, err := os.ReadFile("../registry.yaml")
	if err != nil {
		t.Fatal(err)
	}
	reg, err := Load(data)
	if err != nil {
		t.Fatal(err)
	}
	if errs := reg.Validate(); len(errs) > 0 {
		t.Fatalf("registry.yaml invalid: %v", errs)
	}
}

func TestValidRegistry(t *testing.T) {
	reg, err := Load([]byte(valid()))
	if err != nil {
		t.Fatal(err)
	}
	if errs := reg.Validate(); len(errs) != 0 {
		t.Fatalf("unexpected errors: %v", errs)
	}
}

func TestUnknownFieldRejected(t *testing.T) {
	if _, err := Load([]byte(valid() + "    typo: 1\n")); err == nil {
		t.Fatal("expected unknown field to be rejected")
	}
}

func TestInvalidCases(t *testing.T) {
	cases := map[string]struct {
		mutate func(string) string
		want   string
	}{
		"branch name instead of sha": {func(s string) string { return strings.Replace(s, sha, "main", 1) }, "40-character"},
		"uppercase sha":              {func(s string) string { return strings.Replace(s, sha, strings.ToUpper(sha), 1) }, "40-character"},
		"bad repo":                   {func(s string) string { return strings.Replace(s, "me/alpha", "alpha", 1) }, "owner/name"},
		"bad toolchain":              {func(s string) string { return strings.Replace(s, "toolchain: go", "toolchain: java", 1) }, "toolchain"},
		"missing commands":           {func(s string) string { return strings.Replace(s, "commands: [go build ./...]", "commands: []", 1) }, "commands must not be empty"},
		"multiline command":          {func(s string) string { return strings.Replace(s, "[go build ./...]", "[\"a\\nb\"]", 1) }, "single line"},
		"bad kind":                   {func(s string) string { return strings.Replace(s, "kind: module", "kind: thing", 1) }, "kind"},
		"go without version file":    {func(s string) string { return strings.Replace(s, "go-version-file: go.mod", "", 1) }, "go-version-file"},
		"wrong schema":               {func(s string) string { return strings.Replace(s, "schema: 1", "schema: 2", 1) }, "schema"},
		"missing branch":             {func(s string) string { return strings.Replace(s, "branch: main", "", 1) }, "branch"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			reg, err := Load([]byte(c.mutate(valid())))
			if err != nil {
				t.Fatal(err)
			}
			errs := reg.Validate()
			if len(errs) == 0 {
				t.Fatal("expected a validation error")
			}
			if !strings.Contains(strings.Join(errs, "\n"), c.want) {
				t.Fatalf("errors %v do not mention %q", errs, c.want)
			}
		})
	}
}

func TestDuplicateName(t *testing.T) {
	dup := valid() + strings.SplitN(valid(), "modules:\n", 2)[1]
	reg, err := Load([]byte(dup))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(reg.Validate(), "\n"), "duplicate") {
		t.Fatal("expected duplicate name error")
	}
}

func TestMatrixChannels(t *testing.T) {
	reg, _ := Load([]byte(valid()))
	pinned, err := reg.Matrix("pinned")
	if err != nil || pinned[0].Ref != sha {
		t.Fatalf("pinned: %v %+v", err, pinned)
	}
	head, err := reg.Matrix("head")
	if err != nil || head[0].Ref != "main" {
		t.Fatalf("head: %v %+v", err, head)
	}
	if _, err := reg.Matrix("other"); err == nil {
		t.Fatal("expected error for unknown channel")
	}
}
