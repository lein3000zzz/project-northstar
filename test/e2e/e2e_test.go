// Package e2e generates real projects and runs their own checks. It downloads
// tools and is slow, so it only runs when NORTHSTAR_E2E is set.
package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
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
				"init", dir, "--lang=go", "--arch=hexagonal", "--module=example.com/orders", "--no-git",
			}, tt.flags...)
			if code := cli.Run(args, t.Output(), t.Output()); code != 0 {
				t.Fatalf("init exited with %d", code)
			}
			command(t, dir, "go", "mod", "tidy", "-diff")
			for _, target := range tt.make {
				command(t, dir, "make", target)
			}
		})
	}
}

func command(t *testing.T, dir, name string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), name, args...) // #nosec G204 -- fixed commands
	cmd.Dir = dir
	// Projects are linted at the same time, which golangci-lint refuses unless
	// each run has its own lock.
	cmd.Env = append(os.Environ(), "TMPDIR="+t.TempDir())
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Errorf("%s %v: %v\n%s", name, args, err, out)
	}
}
