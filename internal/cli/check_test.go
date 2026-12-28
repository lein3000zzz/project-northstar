package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// newProject creates a real project and returns its directory.
func newProject(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "orders")
	if code, _, stderr := run(t, initArgs(dir, "--no-git")...); code != exitOK {
		t.Fatal(stderr)
	}
	return dir
}

func addFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil { // #nosec G703 -- test path
		t.Fatal(err)
	}
}

func breakRule(t *testing.T, dir string) {
	t.Helper()
	addFile(t, filepath.Join(dir, "internal", "domain", "x.go"), "package domain\n\nimport _ \"net/http\"\n")
}

func TestCheck(t *testing.T) {
	dir := newProject(t)
	if code, stdout, stderr := run(t, "check", dir); code != exitOK || !strings.HasPrefix(stdout, "OK: ") {
		t.Fatalf("clean project: exit code %d, stdout %q, stderr %q", code, stdout, stderr)
	}

	breakRule(t, dir)
	const want = "internal/domain/x.go:3: net/http may only be imported in internal/adapters, cmd (confine)\n\n1 violation of"
	for _, from := range []string{dir, filepath.Join(dir, "internal", "app")} {
		code, stdout, stderr := run(t, "check", from)
		if code != exitViolations || !strings.HasPrefix(stdout, want) || stderr != "" {
			t.Errorf("from %s: exit code %d, stdout %q, stderr %q", from, code, stdout, stderr)
		}
	}
}

func TestCheckJSON(t *testing.T) {
	dir := newProject(t)
	read := func(wantCode int, args ...string) (result checkResult) {
		t.Helper()
		code, stdout, _ := run(t, append([]string{"check", "--json"}, args...)...)
		if code != wantCode {
			t.Errorf("exit code = %d, want %d", code, wantCode)
		}
		if err := json.Unmarshal([]byte(stdout), &result); err != nil {
			t.Fatalf("%v in %q", err, stdout)
		}
		if result.Violations == nil {
			t.Error("violations is null, want a list")
		}
		return result
	}
	if got := read(exitOK, dir); !got.OK || got.Directory == "" || len(got.Violations) != 0 {
		t.Errorf("clean project: %+v", got)
	}
	breakRule(t, dir)
	if got := read(exitViolations, dir); got.OK || len(got.Violations) != 1 || got.Violations[0].Line != 3 {
		t.Errorf("broken project: %+v", got)
	}
	if got := read(exitError, filepath.Join(dir, "nope")); got.OK || got.Error == "" {
		t.Errorf("missing directory: %+v", got)
	}
}

func TestCheckNeedsAProject(t *testing.T) {
	dir := newProject(t)
	tests := map[string]string{
		filepath.Join(dir, "nope"):   "nope", // must not find the project around it
		filepath.Join(dir, "go.mod"): "is not a directory",
		t.TempDir():                  "no northstar.yaml in",
	}
	for arg, want := range tests {
		for _, command := range []string{"check", "sync"} {
			code, stdout, stderr := run(t, command, arg)
			if code != exitError || stdout != "" || !strings.Contains(stderr, want) {
				t.Errorf("%s %s: exit code %d, stdout %q, stderr %q", command, arg, code, stdout, stderr)
			}
		}
	}
}

func TestSync(t *testing.T) {
	dir := newProject(t)
	path := filepath.Join(dir, "northstar.yaml")
	original, err := os.ReadFile(path) // #nosec G304 -- test path
	if err != nil {
		t.Fatal(err)
	}
	step := func(name, manifest string, wantCheck int, wantSync string) {
		t.Helper()
		if manifest != "" {
			addFile(t, path, manifest)
		}
		if code, stdout, stderr := run(t, "check", dir); code != wantCheck {
			t.Errorf("%s: check exited with %d: %s%s", name, code, stdout, stderr)
		}
		if code, stdout, stderr := run(t, "sync", dir); code != exitOK || !strings.HasPrefix(stdout, wantSync) {
			t.Errorf("%s: sync exited with %d: %s%s", name, code, stdout, stderr)
		}
	}
	step("new project", "", exitOK, "Already up to date.")
	step("rule changed", strings.Replace(string(original), "  plugin: [internal/adapters, cmd]\n", "", 1), exitViolations, "Updated .northstar/golangci.yml")
	step("after sync", "", exitOK, "Already up to date.")
	step("guard off", strings.Replace(string(original), "guard: full", "guard: none", 1), exitError, "Removed .northstar/go-arch-lint.yml")
	step("guard on again", string(original), exitViolations, "Updated .northstar/go-arch-lint.yml")
	step("restored", "", exitOK, "Already up to date.")
}

type fullDisk struct{}

func (fullDisk) Write([]byte) (int, error) { return 0, errors.New("disk full") }

func TestCheckReportsLostOutput(t *testing.T) {
	dir := newProject(t)
	breakRule(t, dir)
	var stderr bytes.Buffer
	if code := testEnvironment(fullDisk{}, &stderr).run([]string{"check", dir}); code != exitError || !strings.Contains(stderr.String(), "disk full") {
		t.Errorf("exit code %d, stderr %q", code, stderr.String())
	}
}

func TestVisible(t *testing.T) {
	for in, want := range map[string]string{"a b/ü.go": "a b/ü.go", "a\x01b.go": `"a\x01b.go"`, "g\u202eh.go": `"g\u202eh.go"`} {
		if got := visible(in); got != want {
			t.Errorf("visible(%q) = %s, want %s", in, got, want)
		}
	}
}
