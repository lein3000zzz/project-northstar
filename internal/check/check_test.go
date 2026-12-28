package check

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/lein3000zzz/project-northstar/internal/guard"
	"github.com/lein3000zzz/project-northstar/internal/manifest"
)

func goManifest() *manifest.Manifest {
	return &manifest.Manifest{
		Schema: 1, Language: "go", Architecture: "hexagonal", Guard: manifest.GuardFull,
		Layers: map[string]manifest.Layer{
			"domain":   {Path: "internal/domain"},
			"app":      {Path: "internal/app", MayImport: []string{"domain"}, External: []string{"example.org/lib"}},
			"adapters": {Path: "internal/adapters", MayImport: []string{"domain", "app"}, External: []string{"*"}, Isolate: true},
			"cmd":      {Path: "cmd", MayImport: []string{"*"}, External: []string{"*"}},
		},
		Confine: map[string][]string{"net$": {"internal/adapters"}, "net/http": {"internal/adapters/web"}},
	}
}

// project writes a project that follows the rules, plus the given files.
func project(t *testing.T, m *manifest.Manifest, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	all := map[string]string{
		"go.mod":                      "module example.com/x\n",
		"cmd/x/main.go":               "package main\nimport _ \"example.com/x/internal/adapters/web\"\nimport _ \"example.org/other\"\n",
		"internal/domain/domain.go":   "package domain\nimport _ \"strings\"\n",
		"internal/app/app.go":         "package app\nimport _ \"example.com/x/internal/domain\"\nimport _ \"example.org/lib/sub\"\n",
		"internal/adapters/web/a.go":  "package web\nimport _ \"net/http\"\nimport _ \"example.com/x/internal/app\"\n",
		"internal/adapters/disk/a.go": "package disk\n",
	}
	generated, err := guard.Files(m)
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range generated {
		all[name] = string(content)
	}
	for name, content := range files {
		all[name] = content
	}
	for name, content := range all {
		write(t, root, name, content)
	}
	return root
}

func write(t *testing.T, root, name, content string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func link(t *testing.T, target, name string) {
	t.Helper()
	if err := os.Symlink(target, name); err != nil {
		t.Skip("cannot create links here:", err)
	}
}

func TestRules(t *testing.T) {
	const (
		http   = "import _ \"net/http\"\n"
		disk   = "import _ \"example.com/x/internal/adapters/disk\"\n"
		domain = "internal/domain/x.go"
	)
	tests := []struct {
		name  string
		files map[string]string
		want  []string // "rule file:line"
	}{
		{"clean", nil, nil},

		// Imports between layers.
		{"inner layer imports outer", map[string]string{domain: "package domain\nimport _ \"example.com/x/internal/app\"\n"}, []string{"import internal/domain/x.go:2"}},
		{"library where none is allowed", map[string]string{domain: "package domain\nimport _ \"example.org/lib\"\n"}, []string{"import internal/domain/x.go:2"}},
		{"library that is not listed", map[string]string{"internal/app/x.go": "package app\nimport _ \"example.org/library\"\n"}, []string{"import internal/app/x.go:2"}},
		{"library without a dot", map[string]string{domain: "package domain\nimport _ \"lib\"\n"}, []string{"import internal/domain/x.go:2"}},
		{"project root", map[string]string{domain: "package domain\nimport _ \"example.com/x\"\n"}, []string{"import internal/domain/x.go:2"}},
		{"backquoted import", map[string]string{"internal/adapters/web/x.go": "package web\nimport _ `example.com/x/cmd/x`\n"}, []string{"import internal/adapters/web/x.go:2"}},
		{"escaped import", map[string]string{"internal/adapters/web/x.go": "package web\nimport _ \"\\x65xample.com/x/cmd/x\"\n"}, []string{"import internal/adapters/web/x.go:2"}},
		{"backquoted standard library", map[string]string{domain: "package domain\nimport _ `strings`\n"}, nil},
		{"misleading line comment", map[string]string{domain: "package domain\n//line other.go:99\nimport _ \"example.org/lib\"\n"}, []string{"import internal/domain/x.go:3"}},

		// Layout.
		{"code outside every layer", map[string]string{"internal/helpers/h.go": "package helpers\n"}, []string{"layout internal/helpers/h.go"}},
		{"code beside vendor", map[string]string{"vendored/x.go": "package vendored\n"}, []string{"layout vendored/x.go"}},
		{"import from outside every layer", map[string]string{
			"internal/helpers/h.go": "package helpers\n", domain: "package domain\nimport _ \"example.com/x/internal/helpers\"\n",
		}, []string{"import internal/domain/x.go:2", "layout internal/helpers/h.go"}},
		{"package that another module supplies", map[string]string{
			"internal/domain/ext/README": "", domain: "package domain\nimport _ \"example.com/x/internal/domain/ext\"\n",
		}, []string{"layout internal/domain/x.go:2"}},
		{"underscore directory", map[string]string{
			"internal/domain/_impl/h.go": "package impl\n" + http, domain: "package domain\nimport _ \"example.com/x/internal/domain/_impl\"\n",
		}, []string{"layout internal/domain/x.go:2"}},
		{"module inside a layer", map[string]string{"internal/adapters/pay/go.mod": "module pay.example\n"}, []string{"layout internal/adapters/pay"}},
		{"module outside every layer", map[string]string{"tools/go.mod": "module tools\n", "tools/t.go": "package tools\n"}, nil},

		// Confined packages.
		{"confined package", map[string]string{domain: "package domain\n" + http}, []string{"confine internal/domain/x.go:2"}},
		{"package below a confined one", map[string]string{domain: "package domain\nimport _ \"net/http/httptest\"\n"}, []string{"confine internal/domain/x.go:2"}},
		{"exact entry", map[string]string{domain: "package domain\nimport _ \"net\"\n"}, []string{"confine internal/domain/x.go:2"}},
		{"exact entry leaves packages below alone", map[string]string{domain: "package domain\nimport _ \"net/url\"\n"}, nil},
		{"directory with a similar name", map[string]string{"internal/adapters/website/x.go": "package website\n" + http}, []string{"confine internal/adapters/website/x.go:2"}},
		{"nested copy of the allowed path", map[string]string{"internal/domain/internal/adapters/web/x.go": "package web\n" + http}, []string{"confine internal/domain/internal/adapters/web/x.go:2"}},
		{"silenced with a comment", map[string]string{domain: "package domain\nimport _ \"net/http\" //nolint\n"}, []string{"confine internal/domain/x.go:2"}},
		{"hidden behind a build tag", map[string]string{domain: "//go:build never\n\npackage domain\n" + http}, []string{"confine internal/domain/x.go:4"}},
		{"marked as generated", map[string]string{domain: "// Code generated by x. DO NOT EDIT.\npackage domain\n" + http}, []string{"confine internal/domain/x.go:3"}},
		{"test file", map[string]string{"internal/domain/x_test.go": "package domain\n" + http}, []string{"confine internal/domain/x_test.go:2"}},

		// Isolated layers.
		{"parts import each other", map[string]string{"internal/adapters/web/x.go": "package web\n" + disk}, []string{"isolate internal/adapters/web/x.go:2"}},
		{"parts share code through the root", map[string]string{"internal/adapters/shared.go": "package adapters\n" + disk}, []string{"isolate internal/adapters/shared.go:2"}},
		{"external test of the same part", map[string]string{"internal/adapters/disk/x_test.go": "package disk_test\n" + disk}, nil},
		{"module block in go.mod", map[string]string{
			"go.mod": "module (\n\texample.com/x\n)\n", "internal/adapters/web/x.go": "package web\n" + disk,
		}, []string{"isolate internal/adapters/web/x.go:2"}},

		// Files that Go does not build.
		{"stale vendor directory", map[string]string{
			"go.mod": "module example.com/x\ngo 1.27.0\nrequire example.org/lib v1.0.0\n", "vendor/modules.txt": "",
		}, nil},
		{"vendored code", map[string]string{"vendor/example.com/y/y.go": "package y\n" + http}, nil},
		{"ignored directory", map[string]string{"_scratch/y.go": "package y\n" + http}, nil},
		{"ignored file", map[string]string{"internal/domain/_draft.go": "package y\n" + http}, nil},
		{"broken test data", map[string]string{"internal/domain/testdata/y.go": "not Go"}, nil},

		{"broken imports do not hide the rest", map[string]string{
			domain: "package domain\nimport {\n", "internal/domain/y.go": "package domain\n" + http,
		}, []string{"confine internal/domain/y.go:2", "syntax internal/domain/x.go:2"}},
		{"loosened configuration", map[string]string{guard.GoDepguardFile: "version: \"2\"\n"}, []string{"config " + guard.GoDepguardFile}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			m := goManifest()
			expect(t, project(t, m, tt.files), m, tt.want...)
		})
	}
}

func TestLinksCannotHideCode(t *testing.T) {
	const bad = "package domain\nimport _ \"net/http\"\n"

	t.Run("project root", func(t *testing.T) {
		m := goManifest()
		root := project(t, m, map[string]string{"internal/domain/x.go": bad})
		alias := filepath.Join(t.TempDir(), "alias")
		link(t, root, alias)
		expect(t, alias, m, "confine internal/domain/x.go:2")
	})
	t.Run("file", func(t *testing.T) {
		m := goManifest()
		root := project(t, m, map[string]string{"internal/domain/impl.txt": bad})
		link(t, "impl.txt", filepath.Join(root, "internal", "domain", "x.go"))
		expect(t, root, m, "layout internal/domain/x.go")
	})
	t.Run("directory in a layer", func(t *testing.T) {
		m := goManifest()
		root := project(t, m, nil)
		link(t, t.TempDir(), filepath.Join(root, "internal", "domain", "helper"))
		expect(t, root, m, "layout internal/domain/helper")
	})
	t.Run("whole layer", func(t *testing.T) {
		m := goManifest()
		root := project(t, m, map[string]string{"moved/x.go": "package domain\n"})
		dir := filepath.Join(root, "internal", "domain")
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
		link(t, filepath.Join("..", "moved"), dir)
		violations, err := Run(t.Context(), root, m)
		if err != nil {
			t.Fatal(err)
		}
		if got := summarize(violations); !slices.Contains(got, "layout internal/domain") {
			t.Errorf("violations = %q", got)
		}
	})
	t.Run("harmless editor lock", func(t *testing.T) {
		m := goManifest()
		root := project(t, m, nil)
		link(t, "nowhere", filepath.Join(root, "internal", "domain", ".#x.go"))
		expect(t, root, m)
	})
}

func TestMissingLayerAndConfiguration(t *testing.T) {
	m := goManifest()
	m.Layers["ports"] = manifest.Layer{Path: "internal/ports"}
	root := project(t, m, nil)
	if err := os.Remove(filepath.Join(root, filepath.FromSlash(guard.GoArchLintFile))); err != nil {
		t.Fatal(err)
	}
	expect(t, root, m, "config "+guard.GoArchLintFile, "layout internal/ports")
}

func TestMisspelledConfineEntry(t *testing.T) {
	m := goManifest()
	m.Confine = map[string][]string{"net/htttp": {"cmd"}, "example.net/unused": {"cmd"}}
	expect(t, project(t, m, nil), m, "config northstar.yaml")
}

func TestLineEndingsDoNotMatter(t *testing.T) {
	m := goManifest()
	generated, err := guard.Files(m)
	if err != nil {
		t.Fatal(err)
	}
	windows := map[string]string{}
	for name, content := range generated {
		windows[name] = strings.ReplaceAll(string(content), "\n", "\r\n")
	}
	expect(t, project(t, m, windows), m)
}

// The environment is set up for building the project, not for this check.
func TestEnvironmentDoesNotMatter(t *testing.T) {
	t.Setenv("GOFLAGS", "-mod=vendor")
	t.Setenv("GOOS", "plan9")
	t.Setenv("GO111MODULE", "off")
	m := goManifest()
	expect(t, project(t, m, nil), m)
}

// A check that could not run must never look like a check that passed.
func TestFailsWhenItCannotCheck(t *testing.T) {
	tests := []struct {
		name   string
		change func(t *testing.T, root string, m *manifest.Manifest)
		want   string
	}{
		{"guard is none", func(_ *testing.T, _ string, m *manifest.Manifest) { m.Guard = manifest.GuardNone }, "nothing to check"},
		{"unknown language", func(_ *testing.T, _ string, m *manifest.Manifest) { m.Language = "cobol" }, "cobol"},
		{"go.mod without a module", func(t *testing.T, root string, _ *manifest.Manifest) { write(t, root, "go.mod", "go 1.27.0\n") }, "missing module declaration"},
		{"no Go files", func(t *testing.T, root string, _ *manifest.Manifest) {
			for _, dir := range []string{"cmd", "internal"} {
				if err := os.RemoveAll(filepath.Join(root, dir)); err != nil {
					t.Fatal(err)
				}
			}
		}, "no Go files"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := goManifest()
			root := project(t, m, nil)
			tt.change(t, root, m)
			if _, err := Run(t.Context(), root, m); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want it to contain %q", err, tt.want)
			}
		})
	}
	t.Run("missing project", func(t *testing.T) {
		if _, err := Run(t.Context(), filepath.Join(t.TempDir(), "nope"), goManifest()); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("err = %v, want %v", err, fs.ErrNotExist)
		}
	})
}

func expect(t *testing.T, root string, m *manifest.Manifest, want ...string) {
	t.Helper()
	violations, err := Run(t.Context(), root, m)
	if err != nil {
		t.Fatal(err)
	}
	if got := summarize(violations); !slices.Equal(got, want) {
		t.Errorf("violations = %q, want %q", got, want)
	}
}

func summarize(violations []Violation) []string {
	var out []string
	for _, v := range violations {
		s := v.Rule + " " + v.File
		if v.Line > 0 {
			s += ":" + strconv.Itoa(v.Line)
		}
		out = append(out, s)
	}
	slices.Sort(out)
	return out
}
