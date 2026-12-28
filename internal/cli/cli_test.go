package cli

import (
	"bytes"
	"strings"
	"testing"
)

func TestRun(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		code       int
		wantStdout string
		wantStderr string
	}{
		{name: "no arguments prints help", code: 0, wantStdout: "Usage:"},
		{name: "version", args: []string{"--version"}, code: 0, wantStdout: "northstar version"},
		{name: "unknown command", args: []string{"nope"}, code: 2, wantStderr: `unknown command "nope"`},
		{name: "unknown flag", args: []string{"--nope"}, code: 2, wantStderr: "unknown flag: --nope"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := testEnvironment(&stdout, &stderr).run(tt.args); code != tt.code {
				t.Errorf("exit code = %d, want %d", code, tt.code)
			}
			checkOutput(t, "stdout", stdout.String(), tt.wantStdout)
			checkOutput(t, "stderr", stderr.String(), tt.wantStderr)
		})
	}
}

func TestLinkedVersion(t *testing.T) {
	previous := version
	t.Cleanup(func() { version = previous })
	version = "v1.2.3"

	var stdout, stderr bytes.Buffer
	if code := testEnvironment(&stdout, &stderr).run([]string{"--version"}); code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr.String())
	}
	if got, want := stdout.String(), "northstar version v1.2.3\n"; got != want {
		t.Errorf("stdout = %q, want %q", got, want)
	}
}

// checkOutput requires a stream to contain want, or to be empty if want is.
func checkOutput(t *testing.T, stream, got, want string) {
	t.Helper()
	if want == "" && got != "" {
		t.Errorf("%s = %q, want it empty", stream, got)
	}
	if !strings.Contains(got, want) {
		t.Errorf("%s = %q, want it to contain %q", stream, got, want)
	}
}
