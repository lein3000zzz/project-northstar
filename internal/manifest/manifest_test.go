package manifest

import (
	"strings"
	"testing"
)

const valid = `schema: 1
language: go
architecture: hexagonal
guard: full
templates: 0.1.0
tools: {go-arch-lint: v1.19.3}
layers:
  domain: {path: internal/domain, may_import: []}
  app: {path: internal/app, may_import: [domain]}
confine:
  net/http: [internal/app]
`

func TestParseValid(t *testing.T) {
	m, err := Parse([]byte(valid))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(m.LayerNames(), ","); got != "app,domain" {
		t.Errorf("layers = %s", got)
	}
}

func TestParseRejects(t *testing.T) {
	tests := []struct{ name, old, new, want string }{
		{"newer schema", "schema: 1", "schema: 2", "schema 2 is not supported"},
		{"typo in a field", "may_import: []", "may_imports: []", "field may_imports not found"},
		{"unknown guard", "guard: full", "guard: strict", `guard "strict" is not one of none, lint, full`},
		{"unknown layer", "[domain]", "[domian]", `no layer named "domian"`},
		{"path outside the project", "internal/domain", "../domain", "not a plain directory path"},
		{"absolute path", "internal/domain", "/domain", "not a plain directory path"},
		{"glob in a path", "internal/domain", "internal/*", "not a plain directory path"},
		{"project root as a path", "internal/domain", ".", "not a plain directory path"},
		{"shared path", "internal/domain", "internal/app", "already belongs to layer app"},
		{"floating tool version", "v1.19.3", "latest", "not an exact version"},
		{"confined to nowhere", "[internal/app]", "[]", "list at least one directory"},
		{"second document", "net/http: [internal/app]\n", "net/http: [internal/app]\n---\nschema: 1\n", "single YAML document"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if !strings.Contains(valid, tt.old) {
				t.Fatalf("test is stale: %q is not in the valid manifest", tt.old)
			}
			_, err := Parse([]byte(strings.Replace(valid, tt.old, tt.new, 1)))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want it to contain %q", err, tt.want)
			}
		})
	}
}

func TestParseEmpty(t *testing.T) {
	if _, err := Parse(nil); err == nil || !strings.Contains(err.Error(), "is empty") {
		t.Errorf("err = %v", err)
	}
}

func TestValidateReportsEveryProblem(t *testing.T) {
	err := (&Manifest{Schema: Schema}).Validate()
	for _, want := range []string{"language", "architecture", "guard", "layers"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want it to mention %s", err, want)
		}
	}
}
