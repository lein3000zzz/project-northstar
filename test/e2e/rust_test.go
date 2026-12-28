package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lein3000zzz/project-northstar/internal/cli"
)

func newRust(t *testing.T, name string, flags ...string) string {
	t.Helper()
	if os.Getenv("NORTHSTAR_E2E") == "" {
		t.Skip("set NORTHSTAR_E2E=1 to run")
	}
	dir := filepath.Join(t.TempDir(), name)
	args := append([]string{"init", dir, "--lang=rust", "--arch=hexagonal", "--no-git", "--offline"}, flags...)
	if code := cli.Run(args, t.Output(), t.Output()); code != 0 {
		t.Fatalf("init exited with %d", code)
	}
	return dir
}

func TestRustProjects(t *testing.T) {
	// The names sort before and after most crates, which matters in Cargo.lock.
	tests := map[string]struct{ flags, make []string }{
		"aardvark": {[]string{"--agents", "--docker"}, []string{"build", "test", "lint"}},
		"zebra":    {[]string{"--no-example"}, []string{"build", "test", "lint"}},
		"orders":   {[]string{"--guard=none", "--no-example"}, []string{"build", "test"}},
	}
	target := t.TempDir() // shared, so that dependencies are built once
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			dir := newRust(t, name, tt.flags...)
			for _, goal := range tt.make {
				cmd := projectCommand(t, dir, "make", goal)
				cmd.Env = append(cmd.Env, "CARGO_TARGET_DIR="+target)
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("make %s: %v\n%s", goal, err, out)
				}
			}
			if len(tt.make) == 3 {
				if code := cli.Run([]string{"check", dir}, t.Output(), t.Output()); code != 0 {
					t.Errorf("check exited with %d", code)
				}
			}
		})
	}
}

// TestRustRulesFire breaks the rules of a generated project.
func TestRustRulesFire(t *testing.T) {
	dir := newRust(t, "orders")
	tests := []struct{ name, file, add, want string }{
		{"domain depends on app", "crates/domain/Cargo.toml", "\n[dependencies]\napp.workspace = true\n", "layer domain may not import app (layer app)"},
		{"app depends on axum", "crates/app/Cargo.toml", "\n[build-dependencies]\naxum.workspace = true\n", "axum may only be imported in crates/adapters/http"},
		{"app uses tokio outside tests", "crates/app/Cargo.toml", "\n[build-dependencies]\ntokio.workspace = true\n", "layer app may not depend on tokio"},
		{"memory depends on http", "crates/adapters/memory/Cargo.toml", "\n[build-dependencies]\nadapter-http.workspace = true\n", "separate parts of layer adapters"},
		{"domain opens files", "crates/domain/src/task.rs", "\nuse std::fs;\n", "std::fs may only be imported in"},
		{"domain opens sockets", "crates/domain/src/task.rs", "\nuse std::net::TcpStream;\n", "std::net::TcpStream may only be imported in"},
		{"domain reads the environment", "crates/domain/src/task.rs", "\nfn a() { std::env::var(\"A\"); }\n", "std::env::var may only be imported in"},
		{"domain includes app", "crates/domain/src/task.rs", "\n#[path = \"../../app/src/tasks.rs\"]\nmod app;\n", "past the dependencies of the crate"},

		{"domain uses addresses", "crates/domain/src/task.rs", "\nuse std::net::IpAddr;\n", ""},
		{"adapter opens files", "crates/adapters/memory/src/lib.rs", "\nuse std::fs;\n", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			file := filepath.Join(dir, filepath.FromSlash(tt.file))
			original, err := os.ReadFile(file) // #nosec G304 -- test path
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = os.WriteFile(file, original, 0o600) }()                     // #nosec G703 -- test path
			if err := os.WriteFile(file, append(original, tt.add...), 0o600); err != nil { // #nosec G703 -- test path
				t.Fatal(err)
			}
			var output strings.Builder
			wantCode := 0
			if tt.want != "" {
				wantCode = 1
			}
			if code := cli.Run([]string{"check", dir}, &output, &output); code != wantCode || !strings.Contains(output.String(), tt.want) {
				t.Errorf("check exited with %d, want %d and %q:\n%s", code, wantCode, tt.want, output.String())
			}
		})
	}
}
