package scaffold_test

import (
	"flag"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/lein3000zzz/project-northstar/internal/bundle"
	"github.com/lein3000zzz/project-northstar/internal/manifest"
	"github.com/lein3000zzz/project-northstar/internal/scaffold"
	"github.com/lein3000zzz/project-northstar/templates"
)

var update = flag.Bool("update", false, "rewrite the snapshots in testdata")

func request() scaffold.Request {
	return scaffold.Request{
		Name: "orders", Module: "example.com/orders", Language: "go", Architecture: "hexagonal",
		Guard: manifest.GuardFull, Example: true, Northstar: "v0.0.0",
	}
}

func typeScript(r *scaffold.Request) { r.Language, r.Module = "typescript", "" }

func rust(r *scaffold.Request) { r.Language, r.Module = "rust", "" }

func generate(t *testing.T, req scaffold.Request) *scaffold.Project {
	t.Helper()
	b, err := bundle.Open(templates.FS)
	if err != nil {
		t.Fatal(err)
	}
	project, err := scaffold.Generate(b, req)
	if err != nil {
		t.Fatal(err)
	}
	return project
}

func TestSnapshots(t *testing.T) {
	tests := map[string]func(*scaffold.Request){
		"go-hexagonal-fasthttp": func(r *scaffold.Request) {
			r.AgentRules, r.Agents, r.Docker = true, scaffold.Agents(), true
		},
		"go-hexagonal-nethttp-lint": func(r *scaffold.Request) {
			r.Options, r.Guard = map[string]string{"http": "nethttp"}, manifest.GuardLint
		},
		"go-hexagonal-minimal": func(r *scaffold.Request) {
			r.Guard, r.Example = manifest.GuardNone, false
		},
		"rust-hexagonal": func(r *scaffold.Request) {
			rust(r)
			r.AgentRules, r.Agents, r.Docker = true, scaffold.Agents(), true
		},
		"rust-hexagonal-minimal": func(r *scaffold.Request) {
			rust(r)
			r.Guard, r.Example = manifest.GuardNone, false
		},
		"typescript-hexagonal": func(r *scaffold.Request) {
			typeScript(r)
			r.AgentRules, r.Agents, r.Docker = true, scaffold.Agents(), true
		},
		"typescript-hexagonal-minimal": func(r *scaffold.Request) {
			typeScript(r)
			r.Guard, r.Example = manifest.GuardNone, false
		},
	}
	for name, change := range tests {
		t.Run(name, func(t *testing.T) {
			req := request()
			change(&req)
			project := generate(t, req)

			var got strings.Builder
			for _, file := range project.Paths() {
				if file == "package-lock.json" || file == "Cargo.lock" {
					continue // long, and written by npm or Cargo
				}
				got.WriteString("==> " + file + " <==\n" + string(project.Files[file]) + "\n")
			}
			path := filepath.Join("testdata", name+".txt")
			if *update {
				if err := os.MkdirAll("testdata", 0o750); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(got.String()), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(path) // #nosec G304 -- fixed test paths
			if err != nil {
				t.Fatal(err)
			}
			if got.String() != string(want) {
				t.Errorf("output differs from %s; if that is intended, run\n  go test ./internal/scaffold -update\nand review the diff", path)
			}
		})
	}
}

func TestAgentFiles(t *testing.T) {
	tests := []struct {
		name       string
		rules      bool
		agents     []string
		rulesFiles int
		claude     int
		gemini     bool
	}{
		{name: "off"},
		{name: "rules only", rules: true, rulesFiles: 5},
		{name: "claude", rules: true, agents: []string{"claude"}, rulesFiles: 5, claude: 5},
		{name: "gemini", rules: true, agents: []string{"gemini"}, rulesFiles: 5, gemini: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := request()
			req.AgentRules, req.Agents = tt.rules, tt.agents
			project := generate(t, req)
			count := func(base string) (n int) {
				for _, file := range project.Paths() {
					if filepath.Base(file) == base {
						n++
					}
				}
				return n
			}
			if got := count("AGENTS.md"); got != tt.rulesFiles {
				t.Errorf("AGENTS.md files = %d, want %d", got, tt.rulesFiles)
			}
			if got := count("CLAUDE.md"); got != tt.claude {
				t.Errorf("CLAUDE.md files = %d, want %d", got, tt.claude)
			}
			if _, got := project.Files[".gemini/settings.json"]; got != tt.gemini {
				t.Errorf("gemini settings = %v, want %v", got, tt.gemini)
			}
		})
	}
}

func TestGenerateRejects(t *testing.T) {
	tests := []struct {
		name   string
		change func(*scaffold.Request)
		want   string
	}{
		{"uppercase name", func(r *scaffold.Request) { r.Name = "Orders" }, "must be lowercase"},
		{"path as name", func(r *scaffold.Request) { r.Name = "../orders" }, "must be lowercase"},
		{"reserved name", func(r *scaffold.Request) { r.Name = "internal" }, "reserved"},
		{"Windows device name", func(r *scaffold.Request) { r.Name = "com1" }, "reserved"},
		{"vendor in module", func(r *scaffold.Request) { r.Module = "example.com/vendor/x" }, "special meaning"},
		{"no module", func(r *scaffold.Request) { r.Module = "" }, "--module"},
		{"bad module", func(r *scaffold.Request) { r.Module = "orders" }, "missing dot"},
		{"unknown language", func(r *scaffold.Request) { r.Language = "cobol" }, "choose one of: go, rust, typescript"},
		{"module for TypeScript", func(r *scaffold.Request) { r.Language = "typescript" }, "--module is not available"},
		{"name that Cargo reserves", func(r *scaffold.Request) { rust(r); r.Name = "deps" }, "reserved by Cargo"},
		{"name of a crate in use", func(r *scaffold.Request) { rust(r); r.Name = "axum" }, "crate it uses"},
		{"name of an own crate", func(r *scaffold.Request) { rust(r); r.Name = "domain" }, "crate it uses"},
		{"unknown architecture", func(r *scaffold.Request) { r.Architecture = "mud" }, "choose one of: hexagonal"},
		{"unknown guard", func(r *scaffold.Request) { r.Guard = "strict" }, "none, lint, full"},
		{"unknown option value", func(r *scaffold.Request) { r.Options = map[string]string{"http": "gin"} }, "fasthttp, nethttp"},
		{"unknown agent", func(r *scaffold.Request) { r.AgentRules, r.Agents = true, []string{"hal"} }, "claude, gemini"},
	}
	b, err := bundle.Open(templates.FS)
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := request()
			tt.change(&req)
			if _, err := scaffold.Generate(b, req); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want it to contain %q", err, tt.want)
			}
		})
	}
}

func TestWrite(t *testing.T) {
	project := generate(t, request())
	dir := filepath.Join(t.TempDir(), "orders")
	if err := project.Write(dir); err != nil {
		t.Fatal(err)
	}
	if got := filesIn(t, dir); !slices.Equal(got, project.Paths()) {
		t.Errorf("wrote %v, want %v", got, project.Paths())
	}
	if err := project.Write(dir); err == nil || !strings.Contains(err.Error(), "is not empty") {
		t.Errorf("second write: err = %v, want a refusal", err)
	}
}

func TestWriteAcceptsFreshRepository(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, ".git"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := generate(t, request()).Write(dir); err != nil {
		t.Fatal(err)
	}
}

func TestWriteCleansUpAfterFailure(t *testing.T) {
	// "a/b" cannot be created because "a" is a file. Sorted order writes "a"
	// first, so there is something to clean up.
	project := &scaffold.Project{Files: map[string][]byte{"0/kept": nil, "a": nil, "a/b": nil}}
	parent := t.TempDir()
	if err := project.Write(filepath.Join(parent, "new", "orders")); err == nil {
		t.Fatal("expected an error")
	}
	if entries, err := os.ReadDir(parent); err != nil || len(entries) != 0 {
		t.Errorf("left behind %v (%v)", entries, err)
	}
}

func TestWriteStaysInsideDirectory(t *testing.T) {
	parent := t.TempDir()
	project := &scaffold.Project{Files: map[string][]byte{"../escaped": []byte("x")}}
	if err := project.Write(filepath.Join(parent, "orders")); err == nil {
		t.Error("expected an error")
	}
	if _, err := os.Stat(filepath.Join(parent, "escaped")); err == nil {
		t.Error("a file was written outside the project")
	}
}

func filesIn(t *testing.T, dir string) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		files = append(files, filepath.ToSlash(rel))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(files)
	return files
}

func TestGenerateRejectsBundleThatIgnoresTheRequest(t *testing.T) {
	const catalog = "schema: 2\nversion: 1.0.0\nlanguages: {go: {title: Go, architectures: {hexagonal: x}}}\n"
	const loose = "schema: 1\nlanguage: go\narchitecture: hexagonal\nguard: none\ntemplates: 1.0.0\n" +
		"layers: {cmd: {path: cmd, may_import: []}}\n"
	b, err := bundle.Open(fstest.MapFS{
		"bundle.yaml":                      {Data: []byte(catalog)},
		"go/hexagonal/northstar.yaml.tmpl": {Data: []byte(loose)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := scaffold.Generate(b, request()); err == nil || !strings.Contains(err.Error(), "does not match the request") {
		t.Errorf("err = %v", err)
	}
}

// Cargo refuses a lock file whose packages are not in order, wherever the
// project's name belongs.
func TestCargoLockIsSorted(t *testing.T) {
	for _, name := range []string{"aardvark", "http-1", "serde-a", "zebra"} {
		req := request()
		rust(&req)
		req.Name = name
		var names []string
		for line := range strings.Lines(string(generate(t, req).Files["Cargo.lock"])) {
			if n, ok := strings.CutPrefix(line, "name = "); ok {
				names = append(names, strings.Trim(n, "\"\n"))
			}
		}
		if !slices.IsSorted(names) || !slices.Contains(names, name) {
			t.Errorf("%s: packages are %v", name, names)
		}
	}
}
