// Command validator checks integration/registry.yaml and emits the module matrix used by
// the nightly integration workflow.
//
//	go run ./integration/validator -registry integration/registry.yaml            # validate only
//	go run ./integration/validator -registry integration/registry.yaml -matrix    # print JSON matrix
//	go run ./integration/validator -registry integration/registry.yaml -matrix -channel head
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Registry is the parsed registry file.
type Registry struct {
	Schema  int      `yaml:"schema"`
	Modules []Module `yaml:"modules"`
}

// Module is one repository tracked by the nightly job.
type Module struct {
	Name          string   `yaml:"name"`
	Kind          string   `yaml:"kind"`
	Repo          string   `yaml:"repo"`
	Ref           string   `yaml:"ref"`
	Branch        string   `yaml:"branch"`
	Toolchain     string   `yaml:"toolchain"`
	GoVersionFile string   `yaml:"go-version-file"`
	NodeVersion   string   `yaml:"node-version"`
	Commands      []string `yaml:"commands"`
	Gate          bool     `yaml:"gate"`
	Manifest      string   `yaml:"manifest"`
}

// MatrixEntry is one element of the GitHub Actions matrix.
type MatrixEntry struct {
	Name          string `json:"name"`
	Kind          string `json:"kind"`
	Repo          string `json:"repo"`
	Ref           string `json:"ref"`
	Toolchain     string `json:"toolchain"`
	GoVersionFile string `json:"go_version_file"`
	NodeVersion   string `json:"node_version"`
	Commands      string `json:"commands"`
	Gate          bool   `json:"gate"`
}

var (
	nameRe   = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	repoRe   = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
	shaRe    = regexp.MustCompile(`^[0-9a-f]{40}$`)
	branchRe = regexp.MustCompile(`^[A-Za-z0-9_./-]+$`)
	nodeRe   = regexp.MustCompile(`^[0-9]+(\.[0-9]+){0,2}$`)
	pathRe   = regexp.MustCompile(`^[A-Za-z0-9_./-]+$`)
)

var (
	toolchains = map[string]bool{"go": true, "rust": true, "node": true}
	kinds      = map[string]bool{"module": true, "related": true}
)

// Load parses registry YAML. Unknown fields are rejected so typos do not pass silently.
func Load(data []byte) (*Registry, error) {
	var r Registry
	dec := yaml.NewDecoder(strings.NewReader(string(data)))
	dec.KnownFields(true)
	if err := dec.Decode(&r); err != nil {
		return nil, fmt.Errorf("parse registry: %w", err)
	}
	return &r, nil
}

// Validate returns every problem found, not just the first.
func (r *Registry) Validate() []string {
	var errs []string
	add := func(format string, a ...any) { errs = append(errs, fmt.Sprintf(format, a...)) }

	if r.Schema != 1 {
		add("schema must be 1, got %d", r.Schema)
	}
	if len(r.Modules) == 0 {
		add("registry has no modules")
	}

	seen := map[string]bool{}
	for i, m := range r.Modules {
		where := fmt.Sprintf("modules[%d] (%s)", i, m.Name)
		switch {
		case !nameRe.MatchString(m.Name):
			add("%s: name must match %s", where, nameRe)
		case seen[m.Name]:
			add("%s: duplicate name", where)
		}
		seen[m.Name] = true

		if !kinds[m.Kind] {
			add("%s: kind must be module or related, got %q", where, m.Kind)
		}
		if !repoRe.MatchString(m.Repo) {
			add("%s: repo must be owner/name, got %q", where, m.Repo)
		}
		if !shaRe.MatchString(m.Ref) {
			add("%s: ref must be a full 40-character lowercase commit SHA, got %q", where, m.Ref)
		}
		if !branchRe.MatchString(m.Branch) {
			add("%s: branch is required and may contain only letters, digits and _ . / -", where)
		}
		if !toolchains[m.Toolchain] {
			add("%s: toolchain must be go, rust or node, got %q", where, m.Toolchain)
		}
		if m.Toolchain == "go" && !pathRe.MatchString(m.GoVersionFile) {
			add("%s: go-version-file is required for go modules", where)
		}
		if m.Toolchain == "node" && !nodeRe.MatchString(m.NodeVersion) {
			add("%s: node-version is required for node modules (for example \"22\")", where)
		}
		if len(m.Commands) == 0 {
			add("%s: commands must not be empty", where)
		}
		for j, c := range m.Commands {
			if strings.TrimSpace(c) == "" {
				add("%s: commands[%d] is empty", where, j)
			}
			if strings.ContainsAny(c, "\n\r") {
				add("%s: commands[%d] must be a single line", where, j)
			}
		}
		if m.Manifest != "" && !pathRe.MatchString(m.Manifest) {
			add("%s: manifest path has unexpected characters", where)
		}
	}
	sort.Strings(errs)
	return errs
}

// Matrix builds the workflow matrix. channel "pinned" tests ref; "head" tests the branch tip.
func (r *Registry) Matrix(channel string) ([]MatrixEntry, error) {
	if channel != "pinned" && channel != "head" {
		return nil, fmt.Errorf("channel must be pinned or head, got %q", channel)
	}
	out := make([]MatrixEntry, 0, len(r.Modules))
	for _, m := range r.Modules {
		ref := m.Ref
		if channel == "head" {
			ref = m.Branch
		}
		out = append(out, MatrixEntry{
			Name: m.Name, Kind: m.Kind, Repo: m.Repo, Ref: ref,
			Toolchain: m.Toolchain, GoVersionFile: m.GoVersionFile, NodeVersion: m.NodeVersion,
			Commands: strings.Join(m.Commands, "\n"), Gate: m.Gate,
		})
	}
	return out, nil
}

func main() {
	registry := flag.String("registry", "integration/registry.yaml", "path to registry.yaml")
	matrix := flag.Bool("matrix", false, "print the JSON matrix on stdout")
	channel := flag.String("channel", "pinned", "pinned (test ref) or head (test branch tip)")
	flag.Parse()

	data, err := os.ReadFile(*registry)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	reg, err := Load(data)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	if errs := reg.Validate(); len(errs) > 0 {
		fmt.Fprintln(os.Stderr, "registry is invalid:")
		for _, e := range errs {
			fmt.Fprintln(os.Stderr, "  -", e)
		}
		os.Exit(1)
	}
	if !*matrix {
		fmt.Fprintf(os.Stderr, "registry ok: %d modules\n", len(reg.Modules))
		return
	}
	entries, err := reg.Matrix(*channel)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	if err := json.NewEncoder(os.Stdout).Encode(entries); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}
