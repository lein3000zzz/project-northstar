// Package e2e generates real projects and runs their own checks. It downloads
// tools and is slow, so it only runs when NORTHSTAR_E2E is set.
package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lein3000zzz/project-northstar/internal/cli"
)

func TestGeneratedProjects(t *testing.T) {
	if os.Getenv("NORTHSTAR_E2E") == "" {
		t.Skip("set NORTHSTAR_E2E=1 to run")
	}
	tests := []struct {
		name  string
		flags []string
		make  []string
	}{
		{"fasthttp", []string{"--agents", "--docker"}, []string{"build", "test", "lint"}},
		{"nethttp", []string{"--http=nethttp"}, []string{"build", "test", "lint"}},
		{"fasthttp-no-example", []string{"--no-example"}, []string{"build", "test", "lint"}},
		{"nethttp-no-example", []string{"--http=nethttp", "--no-example"}, []string{"build", "test", "lint"}},
		{"guard-lint", []string{"--guard=lint"}, []string{"build", "test", "lint"}},
		{"guard-none", []string{"--guard=none"}, []string{"build", "test"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := filepath.Join(t.TempDir(), "orders")
			args := append([]string{
				"init", dir, "--lang=go", "--arch=hexagonal", "--module=example.com/orders", "--no-git", "--offline",
			}, tt.flags...)
			if code := cli.Run(args, t.Output(), t.Output()); code != 0 {
				t.Fatalf("init exited with %d", code)
			}
			command(t, dir, "go", "mod", "tidy", "-diff")
			for _, target := range tt.make {
				command(t, dir, "make", target)
			}
			if strings.HasPrefix(tt.name, "guard-none") {
				return
			}
			if code := cli.Run([]string{"check", dir}, t.Output(), t.Output()); code != 0 {
				t.Errorf("check exited with %d", code)
			}
		})
	}
}

// TestRulesFire adds code to a generated project and checks that the project's
// own lint accepts what the architecture allows and rejects what it does not.
func TestRulesFire(t *testing.T) {
	if os.Getenv("NORTHSTAR_E2E") == "" {
		t.Skip("set NORTHSTAR_E2E=1 to run")
	}
	const module = "example.com/orders"
	tests := []struct {
		name, file, imports string
		want                string // part of the lint output, or empty if allowed
	}{
		{"domain imports app", "internal/domain/x.go", module + "/internal/app", "domain shouldn't depend on"},
		{"domain imports a library", "internal/domain/x.go", "github.com/valyala/fasthttp", "domain shouldn't depend on"},
		{"domain imports net/http", "internal/domain/x.go", "net/http", "only allowed in internal/adapters, cmd"},
		{"domain imports a database", "internal/domain/x.go", "database/sql", "only allowed in internal/adapters, cmd"},
		{"domain imports net", "internal/domain/x.go", "net", "only allowed in internal/adapters, cmd"},
		{"ports import app", "internal/ports/x.go", module + "/internal/app", "ports shouldn't depend on"},
		{"app imports an adapter", "internal/app/x.go", module + "/internal/adapters/memory", "app shouldn't depend on"},
		{"app imports net/http below it", "internal/app/x.go", "net/http/httptest", "only allowed in"},
		{"test imports an adapter", "internal/app/x_test.go", module + "/internal/adapters/memory", "app shouldn't depend on"},
		{"nested path that looks like an adapter", "internal/domain/internal/adapters/x/x.go", "net/http", "only allowed in"},
		{"directory outside the layout", "internal/helpers/x.go", "strings", "not attached to any component"},
		{"adapter imports fasthttp", "internal/adapters/memory/x.go", "github.com/valyala/fasthttp", "only allowed in internal/adapters/http"},

		{"domain imports net/url", "internal/domain/x.go", "net/url", ""},
		{"adapter calls out over HTTP", "internal/adapters/payments/x.go", "net/http", ""},
		{"cmd serves pprof", "cmd/orders/x.go", "net/http/pprof", ""},
		{"vendored dependency", "vendor/example.com/lib/x.go", "strings", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := filepath.Join(t.TempDir(), "orders")
			if code := cli.Run([]string{
				"init", dir, "--lang=go", "--arch=hexagonal", "--module=" + module, "--no-git", "--offline",
			}, t.Output(), t.Output()); code != 0 {
				t.Fatalf("init exited with %d", code)
			}
			file := filepath.Join(dir, filepath.FromSlash(tt.file))
			if err := os.MkdirAll(filepath.Dir(file), 0o750); err != nil {
				t.Fatal(err)
			}
			pkg := filepath.Base(filepath.Dir(file))
			if pkg == "orders" {
				pkg = "main"
			}
			source := fmt.Sprintf("package %s\n\nimport _ %q\n", pkg, tt.imports)
			if err := os.WriteFile(file, []byte(source), 0o600); err != nil {
				t.Fatal(err)
			}
			// The general style lint is irrelevant here, and would also need
			// the vendored example to be a complete one.
			var output strings.Builder
			failed := false
			for _, args := range [][]string{
				{"run", golangciLint, "run", "-c", ".northstar/golangci.yml"},
				{"run", goArchLint, "check", "--output-color=false", "--arch-file", ".northstar/go-arch-lint.yml"},
			} {
				cmd := projectCommand(t, dir, "go", args...)
				cmd.Env = append(cmd.Env, "GOFLAGS=-mod=mod")
				out, err := cmd.CombinedOutput()
				output.Write(out)
				failed = failed || err != nil
			}
			// check must agree with the project's own lint.
			wantCode := 0
			if tt.want != "" {
				wantCode = 1
			}
			if code := cli.Run([]string{"check", dir}, t.Output(), t.Output()); code != wantCode {
				t.Errorf("check exited with %d, want %d", code, wantCode)
			}
			switch {
			case tt.want == "" && failed:
				t.Errorf("allowed code was rejected:\n%s", output.String())
			case tt.want != "" && !failed:
				t.Error("forbidden code was accepted")
			case !strings.Contains(output.String(), tt.want):
				t.Errorf("rejected for another reason, want %q:\n%s", tt.want, output.String())
			}
		})
	}
}

// The versions the generated Makefile uses.
const (
	golangciLint = "github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.16.0"
	goArchLint   = "github.com/fe3dback/go-arch-lint@v1.19.3"
)

func command(t *testing.T, dir, name string, args ...string) {
	t.Helper()
	if out, err := projectCommand(t, dir, name, args...).CombinedOutput(); err != nil {
		t.Errorf("%s %v: %v\n%s", name, args, err, out)
	}
}

func projectCommand(t *testing.T, dir, name string, args ...string) *exec.Cmd {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), name, args...) // #nosec G204 -- fixed commands
	cmd.Dir = dir
	// Projects are linted at the same time, which golangci-lint refuses unless
	// each run has its own lock.
	cmd.Env = append(os.Environ(), "TMPDIR="+t.TempDir())
	return cmd
}
