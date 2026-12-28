package guard_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/lein3000zzz/project-northstar/internal/guard"
	"github.com/lein3000zzz/project-northstar/internal/manifest"
)

func goManifest() *manifest.Manifest {
	return &manifest.Manifest{
		Schema: 1, Language: "go", Architecture: "hexagonal", Guard: manifest.GuardFull,
		Layers: map[string]manifest.Layer{
			"domain": {Path: "internal/domain"},
			"app":    {Path: "internal/app", MayImport: []string{"domain"}, External: []string{"example.com/lib"}},
		},
		Confine: map[string][]string{"net$": {"cmd"}, "net/http": {"cmd", "internal/web"}},
	}
}

func TestGoFiles(t *testing.T) {
	files, err := guard.Files(goManifest())
	if err != nil {
		t.Fatal(err)
	}
	tests := map[string][]string{
		guard.GoArchLintFile: {
			"deepScan: false",
			"  app:\n    mayDependOn:\n      - app\n      - domain\n    canUse:\n      - example.com/lib\n",
			"  domain:\n    mayDependOn:\n      - domain\n",
		},
		guard.GoDepguardFile: {
			"!${base-path}/internal/web/**",
			"pkg: net$\n",
			"pkg: net/http$\n",
			"pkg: net/http/\n",
		},
	}
	for file, wants := range tests {
		for _, want := range wants {
			if !strings.Contains(string(files[file]), want) {
				t.Errorf("%s does not contain %q:\n%s", file, want, files[file])
			}
		}
	}
}

func TestRustRejectsNamesThatCannotMatch(t *testing.T) {
	for _, entry := range []string{"std", "std::", "std::fs::*", "a b", "core::net", ""} {
		m := goManifest()
		m.Language = "rust"
		m.Layers["app"] = manifest.Layer{Path: "crates/app"}
		m.Confine = map[string][]string{entry: {"crates/main"}}
		if _, err := guard.Files(m); err == nil {
			t.Errorf("confine accepts %q", entry)
		}
	}
}

func TestTestExternalIsOnlyForRust(t *testing.T) {
	m := goManifest()
	m.Layers["app"] = manifest.Layer{Path: "internal/app", TestExternal: []string{"example.com/x"}}
	if _, err := guard.Files(m); err == nil {
		t.Error("it would be ignored, which must be an error")
	}
}

func TestGuardNoneHasNoFiles(t *testing.T) {
	m := goManifest()
	m.Guard = manifest.GuardNone
	if files, err := guard.Files(m); err != nil || len(files) != 0 {
		t.Errorf("files = %v, err = %v", files, err)
	}
}

func TestUnknownLanguage(t *testing.T) {
	m := goManifest()
	m.Language = "cobol"
	if _, err := guard.Files(m); err == nil {
		t.Error("expected an error")
	}
}

func TestSync(t *testing.T) {
	dir := t.TempDir()
	m := goManifest()
	both := []string{guard.GoArchLintFile, guard.GoDepguardFile}

	sync := func(step string, wantUpdated, wantRemoved []string) {
		t.Helper()
		updated, removed, err := guard.Sync(dir, m)
		if err != nil {
			t.Fatalf("%s: %v", step, err)
		}
		if !slices.Equal(updated, wantUpdated) || !slices.Equal(removed, wantRemoved) {
			t.Errorf("%s: updated %v and removed %v, want %v and %v", step, updated, removed, wantUpdated, wantRemoved)
		}
	}
	sync("first run", both, nil)
	sync("second run", nil, nil)
	if err := os.WriteFile(filepath.Join(dir, guard.GoDepguardFile), []byte("version: 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sync("after an edit", []string{guard.GoDepguardFile}, nil)
	m.Guard = manifest.GuardNone
	sync("after turning the guard off", nil, both)
	if _, err := os.Stat(filepath.Join(dir, guard.Dir)); err == nil {
		t.Error("an empty directory was left behind")
	}
	sync("still off", nil, nil)
}

func TestGoFilesRejectPackagesThatCannotMatch(t *testing.T) {
	for _, pkg := range []string{"net/http/", "net/http/**", "net/http ", "net/http/$", "**", "example.com/x|.*", ""} {
		m := goManifest()
		m.Confine = map[string][]string{pkg: {"cmd"}}
		if _, err := guard.Files(m); err == nil {
			t.Errorf("confine accepts %q", pkg)
		}
		m = goManifest()
		m.Layers["app"] = manifest.Layer{Path: "internal/app", External: []string{pkg}}
		if _, err := guard.Files(m); err == nil {
			t.Errorf("external accepts %q", pkg)
		}
	}
}

func TestTypeScriptRejectsPackagesThatCannotMatch(t *testing.T) {
	for _, pkg := range []string{"fs", "http/", "node:nope", "Fastify!", "../x", ""} {
		m := goManifest()
		m.Language = "typescript"
		m.Layers["app"] = manifest.Layer{Path: "src/app"}
		m.Confine = map[string][]string{pkg: {"cmd"}}
		if _, err := guard.Files(m); err == nil {
			t.Errorf("confine accepts %q", pkg)
		}
	}
}
