package e2e

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/lein3000zzz/project-northstar/internal/cli"
)

func newTypeScript(t *testing.T, flags ...string) string {
	t.Helper()
	if os.Getenv("NORTHSTAR_E2E") == "" {
		t.Skip("set NORTHSTAR_E2E=1 to run")
	}
	dir := filepath.Join(t.TempDir(), "orders")
	args := append([]string{"init", dir, "--lang=typescript", "--arch=hexagonal", "--no-git", "--offline"}, flags...)
	if code := cli.Run(args, t.Output(), t.Output()); code != 0 {
		t.Fatalf("init exited with %d", code)
	}
	return dir
}

func TestTypeScriptProjects(t *testing.T) {
	tests := map[string]struct{ flags, make []string }{
		"everything":            {[]string{"--agents", "--docker"}, []string{"build", "test", "lint"}},
		"no example":            {[]string{"--no-example"}, []string{"build", "test", "lint"}},
		"guard none":            {[]string{"--guard=none"}, []string{"build", "test"}},
		"guard none no example": {[]string{"--guard=none", "--no-example"}, []string{"build", "test"}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := newTypeScript(t, tt.flags...)
			for _, target := range tt.make {
				command(t, dir, "make", target)
			}
			if len(tt.make) == 3 {
				if code := cli.Run([]string{"check", dir}, t.Output(), t.Output()); code != 0 {
					t.Errorf("check exited with %d", code)
				}
			}
		})
	}
}

// TestTypeScriptRulesFire is TestRulesFire for TypeScript. All cases share a
// project, because installing its packages is slow.
func TestTypeScriptRulesFire(t *testing.T) {
	t.Parallel()
	dir := newTypeScript(t)
	command(t, dir, "npm", "ci")
	tests := []struct {
		name, file, source string
		rule               string // part of the lint output, or empty if allowed
		onlyCheck          bool   // the linter cannot see it
	}{
		{"domain imports app", "src/domain/x.ts", `import "../app/tasks.ts";`, "domain-layers", false},
		{"domain imports a type from app", "src/domain/x.ts", `export type { Tasks } from "../app/tasks.ts";`, "domain-layers", false},
		{"ports import app", "src/ports/x.ts", `import "../app/tasks.ts";`, "ports-layers", false},
		{"app imports an adapter", "src/app/x.ts", `import "../adapters/memory/tasks.ts";`, "app-layers", false},
		{"app imports a type from a package", "src/app/x.ts", `export type { FastifyInstance } from "fastify";`, "app-packages", false},
		{"domain imports node:http", "src/domain/x.ts", `import "node:http";`, "confine", false},
		{"domain imports http", "src/domain/x.ts", `import "http";`, "confine", false},
		{"domain imports fs/promises", "src/domain/x.ts", `import "node:fs/promises";`, "confine", false},
		{"adapter imports fastify", "src/adapters/memory/x.ts", `import "fastify";`, "confine", false},
		{"adapter imports another", "src/adapters/memory/x.ts", `import "../http/server.ts";`, "adapters-isolate", false},
		{"adapters share code through their root", "src/adapters/x.ts", `import "./memory/tasks.ts";`, "adapters-isolate-root", false},
		{"adapter imports main", "src/adapters/memory/x.ts", `import "../../main/index.ts";`, "adapters-layers", false},
		{"adapter imports from outside the layers", "src/adapters/memory/x.ts", `import "../../../biome.json" with { type: "json" };`, "outside-layers", false},
		{"directory outside the layout", "src/helpers/x.ts", "export {};", "", true},
		{"computed import", "src/domain/x.ts", "import(`../${process.argv[2]}.ts`);", "", true},

		{"domain imports node:crypto", "src/domain/x.ts", `import "node:crypto";`, "", false},
		{"adapter calls out over HTTP", "src/adapters/payments/x.ts", `import "node:https";`, "", false},
		{"adapter uses its own files", "src/adapters/memory/x.ts", `import "./tasks.ts";`, "", false},
		{"test imports everything", "tests/x.ts", `import "fastify"; import "../src/main/index.ts";`, "confine", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			file := filepath.Join(dir, filepath.FromSlash(tt.file))
			made := !exists(filepath.Dir(file))
			if err := os.MkdirAll(filepath.Dir(file), 0o750); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, []byte(tt.source+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			defer func() {
				_ = os.Remove(file)
				if made {
					_ = os.Remove(filepath.Dir(file))
				}
			}()

			lint := projectCommand(t, dir, filepath.Join(dir, "node_modules", ".bin", "depcruise"),
				"--config", ".northstar/dependency-cruiser.cjs", "src", "tests")
			output, err := lint.CombinedOutput()
			if _, failed := err.(*exec.ExitError); err != nil && !failed { //nolint:errorlint // not wrapped
				t.Fatal(err)
			}
			if (err != nil) != (tt.rule != "") || !strings.Contains(string(output), tt.rule) {
				t.Errorf("lint: %v, want rule %q\n%s", err, tt.rule, output)
			}
			wantCode := 0
			if tt.rule != "" || tt.onlyCheck {
				wantCode = 1
			}
			var found strings.Builder
			if code := cli.Run([]string{"check", dir}, &found, t.Output()); code != wantCode {
				t.Errorf("check exited with %d, want %d", code, wantCode)
			}
			if wantCode != 0 && !strings.HasPrefix(found.String(), tt.file) {
				t.Errorf("check did not report %s:\n%s", tt.file, found.String())
			}
		})
	}
}

func exists(name string) bool {
	_, err := os.Stat(name)
	return err == nil
}

// TestTypeScriptShutdown stops a server while a client keeps a connection open
// without finishing its request.
func TestTypeScriptShutdown(t *testing.T) {
	t.Parallel()
	dir := newTypeScript(t)
	command(t, dir, "npm", "ci", "--omit=dev")

	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := free.Addr().String()
	if err := free.Close(); err != nil {
		t.Fatal(err)
	}
	server := projectCommand(t, dir, "node", "src/main/index.ts")
	server.Env = append(server.Env, "ADDR="+address)
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	var client net.Conn
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if client, err = net.Dial("tcp", address); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(err)
		}
	}
	defer func() { _ = client.Close() }()
	if _, err := client.Write([]byte("GET /healthz HTTP/1.1\r\n")); err != nil {
		t.Fatal(err)
	}
	if err := server.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	timeout := time.AfterFunc(30*time.Second, func() { _ = server.Process.Kill() })
	defer timeout.Stop()
	if err := server.Wait(); err != nil {
		t.Errorf("the server did not stop by itself: %v", err)
	}
}
