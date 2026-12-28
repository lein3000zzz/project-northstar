package cli

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lein3000zzz/lein3000-ui-cli-go/lein"

	"github.com/lein3000zzz/project-northstar/internal/manifest"
)

// answer runs init as if a person typed the lines and then closed the input.
func answer(t *testing.T, lines []string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	env := testEnvironment(&out, &errOut)
	env.asker = plainAsker{in: bufio.NewReader(strings.NewReader(strings.Join(append(lines, ""), "\n"))), out: &errOut}
	code = env.run(append([]string{"init", "--offline", "--no-git"}, args...))
	return code, out.String(), errOut.String()
}

func expectNothingCreated(t *testing.T) {
	t.Helper()
	if entries, err := os.ReadDir("."); err != nil || len(entries) > 0 {
		t.Errorf("left behind %v (%v)", entries, err)
	}
}

func TestPrompts(t *testing.T) {
	t.Chdir(t.TempDir())
	code, stdout, stderr := answer(t, []string{
		"", "Bad Name", "orders", // directory
		"", "1", // language, which has no default
		"9", "1", // architecture
		"orders", "example.com/orders", // module
		"2", // HTTP library: nethttp
		"2", // guard: lint
		"2", // agent rules: yes
	})
	if code != exitOK || !strings.Contains(stdout, "Created orders") {
		t.Fatalf("exit code %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	m, err := manifest.Load("orders")
	if err != nil {
		t.Fatal(err)
	}
	if m.Options["http"] != "nethttp" || m.Guard != manifest.GuardLint {
		t.Errorf("manifest = %+v", m)
	}
	if _, err := os.Stat(filepath.Join("orders", "CLAUDE.md")); err != nil {
		t.Error(err)
	}
}

func TestPromptDefaults(t *testing.T) {
	t.Chdir(t.TempDir())
	code, _, stderr := answer(t, []string{"", "", ""}, "orders", "--lang=go", "--arch=hexagonal", "--module=")
	if code != 130 { // the module has no default, and then the input ends
		t.Fatalf("exit code %d, stderr %q", code, stderr)
	}
	expectNothingCreated(t)

	code, _, stderr = answer(t, []string{"example.com/orders", "", "", ""}, "orders", "--lang=go", "--arch=hexagonal")
	if code != exitOK {
		t.Fatalf("exit code %d, stderr %q", code, stderr)
	}
	m, err := manifest.Load("orders")
	if err != nil {
		t.Fatal(err)
	}
	if m.Options["http"] != "fasthttp" || m.Guard != manifest.GuardFull {
		t.Errorf("manifest = %+v", m)
	}
	if _, err := os.Stat(filepath.Join("orders", "AGENTS.md")); err == nil {
		t.Error("agent rules are off by default")
	}
}

func TestPromptsSkipWhatFlagsAnswer(t *testing.T) {
	t.Chdir(t.TempDir())
	code, stdout, stderr := answer(t, []string{"example.com/orders"},
		"orders", "--lang=go", "--arch=hexagonal", "--http=nethttp", "--guard=none", "--agents=gemini")
	if code != exitOK || strings.Count(stderr, "Which Go module path") != 1 {
		t.Fatalf("exit code %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	for _, title := range []string{"directory?", "language?", "architecture?", "HTTP library", "strictly", "coding agents"} {
		if strings.Contains(stderr, title) {
			t.Errorf("asked about %q although a flag answers it", title)
		}
	}
}

func TestNoPromptsWhenNothingIsMissing(t *testing.T) {
	t.Chdir(t.TempDir())
	code, _, stderr := answer(t, nil, "orders", "--lang=go", "--arch=hexagonal", "--module=example.com/orders")
	if code != exitOK || stderr != "" {
		t.Errorf("exit code %d, stderr %q", code, stderr)
	}
}

func TestNoPromptsWithJSON(t *testing.T) {
	t.Chdir(t.TempDir())
	code, stdout, stderr := answer(t, nil, "orders", "--json")
	if code != exitError || !strings.Contains(stderr, "missing --lang") || stdout != "" {
		t.Errorf("exit code %d, stdout %q, stderr %q", code, stdout, stderr)
	}
}

func TestBadFlagsAreReportedBeforeAnyQuestion(t *testing.T) {
	for _, flag := range []string{
		"--name=Bad Name", "--guard=strict", "--agents=hal", "--lang=cobol", "--arch=mud --lang=go", "--http=gin --lang=go", "--module=x --lang=go",
	} {
		t.Run(flag, func(t *testing.T) {
			t.Chdir(t.TempDir())
			args := strings.Split(flag, " --")
			for i := range args[1:] {
				args[i+1] = "--" + args[i+1]
			}
			code, _, stderr := answer(t, nil, args...)
			if code != exitError || strings.Contains(stderr, "> ") || strings.Contains(stderr, "cancelled") {
				t.Errorf("exit code %d, stderr %q", code, stderr)
			}
		})
	}
}

// Closing the input must not accept the remaining defaults.
func TestEndOfInputCancels(t *testing.T) {
	for name, lines := range map[string][]string{
		"at once": nil, "after a bad choice": {"orders", "9"}, "with only defaults left": {"orders", "1", "1", "example.com/orders"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			if code, _, stderr := answer(t, lines); code != 130 || !strings.HasSuffix(stderr, "\ncancelled, nothing was created\n") {
				t.Errorf("exit code %d, stderr %q", code, stderr)
			}
			expectNothingCreated(t)
		})
	}
}

func TestSignalCancelsQuestion(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(20*time.Millisecond, cancel)
	silent, w := io.Pipe()
	defer func() { _ = w.Close() }()
	var value string
	err := plainAsker{in: bufio.NewReader(silent), out: io.Discard}.
		ask(ctx, []question{{title: "Name", value: &value, validate: func(string) error { return nil }}})
	if !errors.Is(err, lein.ErrCancelled) {
		t.Errorf("err = %v, want %v", err, lein.ErrCancelled)
	}
}

func TestExpandHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	for dir, want := range map[string]string{
		"orders": "orders", "a~b": "a~b", "~": home, "~/orders": filepath.Join(home, "orders"),
	} {
		if got, err := expandHome(dir); err != nil || got != want {
			t.Errorf("expandHome(%q) = %q, %v, want %q", dir, got, err, want)
		}
	}
	if got, err := expandHome("  my dir "); err != nil || got != "my dir" {
		t.Errorf("surrounding spaces: %q, %v", got, err)
	}
	if got, err := expandHome("~someone/orders"); err == nil {
		t.Errorf("~someone became %q", got)
	}
}

func TestHomeInPrompt(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Chdir(t.TempDir())
	code, _, stderr := answer(t, []string{"~/orders", "1", "1", "example.com/orders", "", "", ""})
	if code != exitOK {
		t.Fatalf("exit code %d, stderr %q", code, stderr)
	}
	if _, err := os.Stat(filepath.Join(home, "orders", manifest.FileName)); err != nil {
		t.Error(err)
	}
	expectNothingCreated(t)
}

func TestFallbackWhileAsking(t *testing.T) {
	t.Chdir(t.TempDir())
	source := published{}
	source.publish(t, "99.0.0", "values: [fasthttp, nethttp]", "values: [fasthttp]")

	var stdout, stderr bytes.Buffer
	env := testEnvironment(&stdout, &stderr)
	env.source.Client.Transport = source
	env.asker = plainAsker{in: bufio.NewReader(strings.NewReader("example.com/orders\n\n\n")), out: &stderr}
	code := env.run([]string{"init", "orders", "--no-git", "--lang=go", "--arch=hexagonal", "--http=nethttp"})
	if code != exitOK || !strings.Contains(stderr.String(), "do not work here") {
		t.Errorf("exit code %d, stderr %q", code, stderr.String())
	}
}

func TestShellQuote(t *testing.T) {
	for in, want := range map[string]string{"a/b-c": "a/b-c", "my dir": "'my dir'", "a$HOME": "'a$HOME'", "it's": `'it'\''s'`, "a\tb's": `$'a\tb\'s'`} {
		if got := shellQuote(in); got != want {
			t.Errorf("shellQuote(%q) = %s, want %s", in, got, want)
		}
	}
}
