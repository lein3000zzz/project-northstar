//go:build !windows

package e2e

import (
	"bytes"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"

	"github.com/lein3000zzz/project-northstar/internal/cli"
	"github.com/lein3000zzz/project-northstar/internal/manifest"
)

// screen collects what a program writes to its terminal.
type screen struct {
	mu   sync.Mutex
	text bytes.Buffer
}

func (s *screen) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.text.Write(p)
}

func (s *screen) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.text.String()
}

// TestQuestions answers init's questions in a real terminal.
func TestQuestions(t *testing.T) {
	if os.Getenv("NORTHSTAR_E2E") == "" {
		t.Skip("set NORTHSTAR_E2E=1 to run")
	}
	binary := filepath.Join(t.TempDir(), "northstar")
	if out, err := exec.CommandContext(t.Context(), "go", "build", "-o", binary, "../../cmd/northstar").CombinedOutput(); err != nil { // #nosec G204 -- fixed command
		t.Fatalf("%v\n%s", err, out)
	}
	const (
		enter  = "\r"
		down   = "\x1b[B"
		cancel = "\x03"
	)
	type step struct{ wait, keys string }
	all := []step{
		{"Which directory?", "Bad Name" + enter},
		{"must be lowercase", "\x15orders" + enter},
		{"Which language?", enter},
		{"Which architecture?", enter},
		{"Which Go module path", "example.com/orders" + enter},
		{"Which HTTP library?", down + enter},
		{"How strictly", enter},
		{"coding agents?", "y"},
	}
	silent, err := net.Listen("tcp", "127.0.0.1:0") // accepts, and never answers
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = silent.Close() })
	stuck := t.TempDir() // holds a go command that hangs
	script := "#!/bin/sh\necho go is running >/dev/tty\nexec sleep 30\n"
	if err := os.WriteFile(filepath.Join(stuck, "go"), []byte(script), 0o700); err != nil { // #nosec G306 -- must be executable
		t.Fatal(err)
	}
	project := filepath.Join(t.TempDir(), "orders")
	if code := cli.Run([]string{"init", project, "--lang=go", "--arch=hexagonal", "--module=example.com/orders", "--no-git", "--offline"},
		t.Output(), t.Output()); code != 0 {
		t.Fatalf("init exited with %d", code)
	}
	offline := []string{"init", "--offline", "--no-git"}
	online := []string{"init", "--no-git"}
	proxy := []string{"HTTPS_PROXY=http://" + silent.Addr().String()}
	stuckGo := []string{"PATH=" + stuck + ":" + os.Getenv("PATH")}

	tests := []struct {
		name   string
		args   []string
		env    []string
		steps  []step
		signal os.Signal
		code   int
	}{
		{name: "all answered", args: offline, steps: all},
		{name: "cancelled", args: offline, steps: []step{all[0], {"must be lowercase", cancel}}, code: 130},
		{name: "terminated", args: offline, steps: []step{{"Which directory?", ""}}, signal: syscall.SIGTERM, code: 143},
		{name: "plain, cancelled", args: offline, env: []string{"ACCESSIBLE=1"}, steps: []step{{"Which directory?", cancel}}, code: 130},
		{name: "plain, terminated", args: offline, env: []string{"ACCESSIBLE=1"}, steps: []step{{"Which directory?", ""}}, signal: syscall.SIGTERM, code: 143},
		{name: "plain, input closed", args: offline, env: []string{"TERM=dumb"}, steps: []step{{"Which directory?", "\x04"}}, code: 130},
		{name: "download cancelled", args: online, env: proxy, steps: []step{{"Looking for newer templates", cancel}}, code: 130},
		{name: "download terminated", args: online, env: proxy, steps: []step{{"Looking for newer templates", ""}}, signal: syscall.SIGTERM, code: 143},
		{name: "check cancelled", args: []string{"check", project}, env: stuckGo, steps: []step{{"go is running", cancel}}, code: 130},
		{name: "check terminated", args: []string{"check", project}, env: stuckGo, steps: []step{{"go is running", ""}}, signal: syscall.SIGTERM, code: 143},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			cmd := exec.CommandContext(t.Context(), binary, tt.args...) // #nosec G204 -- built above
			cmd.Dir = dir
			cmd.Env = append(append(os.Environ(), "CI=", "TERM=xterm-256color"), tt.env...)
			terminal, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 40, Cols: 100})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = terminal.Close() }()
			var output screen
			go func() { _, _ = io.Copy(&output, terminal) }()

			for _, s := range tt.steps {
				for deadline := time.Now().Add(10 * time.Second); !strings.Contains(output.String(), s.wait); {
					if time.Now().After(deadline) {
						_ = cmd.Process.Kill()
						t.Fatalf("%q never appeared in %q", s.wait, output.String())
					}
					time.Sleep(10 * time.Millisecond)
				}
				if _, err := terminal.WriteString(s.keys); err != nil {
					t.Fatal(err)
				}
			}
			if tt.signal != nil {
				if err := cmd.Process.Signal(tt.signal); err != nil {
					t.Fatal(err)
				}
			}
			timeout := time.AfterFunc(10*time.Second, func() { _ = cmd.Process.Kill() })
			defer timeout.Stop()
			err = cmd.Wait()
			if exit, ok := errors.AsType[*exec.ExitError](err); err != nil && !ok {
				t.Fatal(err)
			} else if ok && exit.ExitCode() != tt.code || !ok && tt.code != 0 {
				t.Fatalf("ended with %v, want exit code %d; screen: %q", err, tt.code, output.String())
			}
			if tt.code != 0 {
				if entries, err := os.ReadDir(dir); err != nil || len(entries) > 0 {
					t.Errorf("left behind %v (%v)", entries, err)
				}
				return
			}
			m, err := manifest.Load(filepath.Join(dir, "orders"))
			if err != nil {
				t.Fatal(err)
			}
			if m.Options["http"] != "nethttp" || m.Guard != manifest.GuardFull {
				t.Errorf("manifest = %+v", m)
			}
			if _, err := os.Stat(filepath.Join(dir, "orders", "AGENTS.md")); err != nil {
				t.Error(err)
			}
		})
	}
}
