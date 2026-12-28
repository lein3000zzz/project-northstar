package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/lein3000zzz/lein3000-ui-cli-go/lein"

	"github.com/lein3000zzz/project-northstar/internal/fetch"
)

func run(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = testEnvironment(&out, &errOut).run(args)
	return code, out.String(), errOut.String()
}

// testEnvironment never reaches the network: its source has nothing to offer.
func testEnvironment(stdout, stderr io.Writer) environment {
	return environment{
		stdin: strings.NewReader(""), stdout: stdout, ui: lein.New(lein.WithOutputs(stdout, stderr)),
		source: fetch.Source{URL: "https://templates.invalid", Client: &http.Client{Transport: published(nil)}},
	}
}

func initArgs(dir string, extra ...string) []string {
	return append([]string{"init", dir, "--lang", "go", "--arch", "hexagonal", "--module", "example.com/orders"}, extra...)
}

func TestInitCreatesProject(t *testing.T) {
	// Without this, a repository around the temp directory would be found.
	t.Setenv("GIT_CEILING_DIRECTORIES", os.TempDir())
	dir := filepath.Join(t.TempDir(), "orders")
	code, stdout, stderr := run(t, initArgs(dir)...)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %s", code, stderr)
	}
	if !strings.Contains(stdout, "Created orders (go, hexagonal)") {
		t.Errorf("stdout = %q", stdout)
	}
	for _, file := range []string{"northstar.yaml", "cmd/orders/main.go", ".northstar/go-arch-lint.yml", ".git/HEAD"} {
		if _, err := os.Stat(filepath.Join(dir, file)); err != nil {
			t.Error(err)
		}
	}
}

func TestInitJSON(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "orders")
	code, stdout, stderr := run(t, initArgs(dir, "--json", "--dry-run", "--http", "nethttp")...)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %s", code, stderr)
	}
	var result initResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("%v in %s", err, stdout)
	}
	if result.Name != "orders" || !result.DryRun || result.Options["http"] != "nethttp" ||
		!slices.Contains(result.Files, "northstar.yaml") {
		t.Errorf("result = %+v", result)
	}
	if _, err := os.Stat(dir); err == nil {
		t.Error("--dry-run created the directory")
	}
}

func TestInitNoGit(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "orders")
	if code, _, stderr := run(t, initArgs(dir, "--no-git")...); code != 0 {
		t.Fatal(stderr)
	}
	if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
		t.Error("--no-git created a repository")
	}
}

func TestInitErrors(t *testing.T) {
	full := t.TempDir()
	if err := os.WriteFile(filepath.Join(full, "notes.txt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"nothing chosen", []string{"init", "orders"}, "missing --lang and --arch and --module"},
		{"no module", []string{"init", "orders", "-l", "go", "-a", "hexagonal"}, "missing --module"},
		{"unusable directory name", initArgs("My Orders"), "set one with --name"},
		{"directory in use", initArgs(full, "--name", "orders"), "is not empty (found notes.txt)"},
		{"directory in use, dry run", initArgs(full, "--name", "orders", "--dry-run"), "is not empty"},
		{"agents without equals sign", []string{"init", "--agents", "claude", "-l", "go", "-a", "hexagonal"}, "--agents=claude"},
		{"several agents without equals sign", []string{"init", "--agents", "claude,gemini", "--name", "x", "-l", "go", "-a", "hexagonal"}, "--agents=claude,gemini"},
		{"all agents and an unknown one", initArgs("orders", "--agents=all,hal", "--dry-run"), "do not combine"},
		{"unknown agent", initArgs("orders", "--agents=hal", "--dry-run"), `unknown agent "hal"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			code, stdout, stderr := run(t, tt.args...)
			if code != exitError || !strings.Contains(stderr, tt.want) || stdout != "" {
				t.Errorf("exit code %d, stdout %q, stderr %q, want stderr to contain %q", code, stdout, stderr, tt.want)
			}
			if entries, err := os.ReadDir("."); err != nil || len(entries) > 0 {
				t.Errorf("left behind %v (%v)", entries, err)
			}
		})
	}
}

func TestPinnedVersion(t *testing.T) {
	for version, want := range map[string]string{
		"v0.1.0":  "v0.1.0",
		"0.1.0":   "v0.1.0",
		"(devel)": "latest",
		"v0.0.0-20261227123122-7d522d746b48+dirty": "latest",
	} {
		if got := pinnedVersion(version); got != want {
			t.Errorf("pinnedVersion(%q) = %q, want %q", version, got, want)
		}
	}
}

func TestMessagesCannotControlTheTerminal(t *testing.T) {
	var stdout, stderr bytes.Buffer
	env := testEnvironment(&stdout, &stderr)
	env.ui.Report(errors.New("a\x1b]52;c;eA==\ab"))
	env.ui.Notice("a", "b\x1b[2Jc")
	if strings.ContainsAny(stderr.String(), "\x1b\a") {
		t.Errorf("stderr = %q", stderr.String())
	}
}
