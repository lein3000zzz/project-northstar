package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/lein3000zzz/project-northstar/internal/manifest"
)

// answer runs init as if a person typed the lines.
func answer(t *testing.T, lines []string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	env := testEnvironment(&out, &errOut)
	env.interactive, env.accessible = true, true
	// One byte at a time, because each question reads ahead.
	env.stdin = iotest.OneByteReader(strings.NewReader(strings.Join(lines, "\n") + "\n"))
	code = env.run(append([]string{"init", "--offline", "--no-git"}, args...))
	return code, out.String(), errOut.String()
}

func TestPrompts(t *testing.T) {
	t.Chdir(t.TempDir())
	code, stdout, stderr := answer(t, []string{
		"Bad Name", "orders", // directory
		"1",                            // language
		"1",                            // architecture
		"orders", "example.com/orders", // module
		"2", // HTTP library: nethttp
		"2", // guard: lint
		"y", // agent rules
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

func TestPromptsSkipWhatFlagsAnswer(t *testing.T) {
	t.Chdir(t.TempDir())
	code, stdout, stderr := answer(t, []string{"example.com/orders"},
		"orders", "--lang=go", "--arch=hexagonal", "--http=nethttp", "--guard=none", "--agents=gemini")
	if code != exitOK || strings.Count(stderr, "Go module path") != 1 {
		t.Fatalf("exit code %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	for _, title := range []string{"Directory", "Language", "Architecture", "HTTP library", "strictly", "coding agents"} {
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
	if code != exitError || !strings.Contains(stderr, "missing --lang") || json.Valid([]byte(stdout)) {
		t.Errorf("exit code %d, stdout %q, stderr %q", code, stdout, stderr)
	}
}
