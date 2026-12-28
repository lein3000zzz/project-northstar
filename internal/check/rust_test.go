package check

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lein3000zzz/project-northstar/internal/manifest"
)

func rustManifest() *manifest.Manifest {
	return &manifest.Manifest{
		Schema: 1, Language: "rust", Architecture: "hexagonal", Guard: manifest.GuardFull,
		Layers: map[string]manifest.Layer{
			"domain":   {Path: "crates/domain"},
			"app":      {Path: "crates/app", MayImport: []string{"domain"}, External: []string{"uuid"}, TestExternal: []string{"tokio"}},
			"adapters": {Path: "crates/adapters", MayImport: []string{"domain", "app"}, External: []string{"*"}, Isolate: true},
			"main":     {Path: "crates/main", MayImport: []string{"*"}, External: []string{"*"}},
		},
		Confine: map[string][]string{
			"axum": {"crates/adapters/web"}, "std::fs": {"crates/adapters", "crates/main"},
			"std::net::TcpStream": {"crates/adapters"},
		},
	}
}

func crate(name string, dependencies ...string) string {
	return "[package]\nname = \"" + name + "\"\nversion = \"0.1.0\"\nedition = \"2024\"\n[dependencies]\n" + strings.Join(dependencies, "\n") + "\n"
}

const rustWorkspace = "[workspace]\nresolver = \"3\"\nmembers = [\"crates/domain\", \"crates/app\", \"crates/adapters/*\", \"crates/main\"]\n"

func rustFiles(t *testing.T, m *manifest.Manifest, files map[string]string) string {
	t.Helper()
	if _, err := exec.LookPath("cargo"); err != nil && os.Getenv("CI") == "" {
		t.Skip("cargo is not installed")
	}
	return writeProject(t, m, map[string]string{
		"Cargo.toml":                      rustWorkspace,
		"crates/domain/Cargo.toml":        crate("domain"),
		"crates/domain/src/lib.rs":        "use std::{fmt, net::IpAddr};\n",
		"crates/app/Cargo.toml":           crate("app", `domain = { path = "../domain" }`, `uuid = "1"`, "[dev-dependencies]", `tokio = "1"`),
		"crates/app/src/lib.rs":           "use domain::A;\n",
		"crates/adapters/web/Cargo.toml":  crate("web", `app = { path = "../../app" }`, `axum = "0.8"`),
		"crates/adapters/web/src/lib.rs":  "use std::net::TcpStream;\n",
		"crates/adapters/disk/Cargo.toml": crate("disk", `domain = { path = "../../domain" }`),
		"crates/adapters/disk/src/lib.rs": "use std::fs;\n",
		"crates/main/Cargo.toml":          crate("orders", `web = { path = "../adapters/web" }`, `disk = { path = "../adapters/disk" }`),
		"crates/main/src/main.rs":         "fn main() {}\n",
		"target/debug/build/x/out/x.rs":   "use std::fs;\n",
	}, files)
}

func TestRustRules(t *testing.T) {
	const (
		domain = "crates/domain/src/x.rs"
		toml   = "crates/domain/Cargo.toml"
		disk   = "crates/adapters/disk/Cargo.toml"
	)
	tests := []struct {
		name  string
		files map[string]string
		want  []string // "rule file:line"
	}{
		{"clean", nil, nil},

		// Dependencies between crates.
		{"inner layer depends on outer", map[string]string{toml: crate("domain", `app = { path = "../app" }`), "crates/app/Cargo.toml": crate("app", `tokio = "1"`)}, []string{"import crates/app/Cargo.toml", "import crates/domain/Cargo.toml"}},
		{"renamed", map[string]string{toml: crate("domain", `other = { path = "../main", package = "orders" }`)}, []string{"import crates/domain/Cargo.toml"}},
		{"only for tests", map[string]string{toml: crate("domain", "[dev-dependencies]", `web = { path = "../adapters/web" }`)}, []string{"import crates/domain/Cargo.toml"}},
		{"only for the build", map[string]string{toml: crate("domain", "[build-dependencies]", `web = { path = "../adapters/web" }`)}, []string{"import crates/domain/Cargo.toml"}},
		{"only on one platform", map[string]string{toml: crate("domain", `[target.'cfg(windows)'.dependencies]`, `web = { path = "../adapters/web" }`)}, []string{"import crates/domain/Cargo.toml"}},
		{"adapters depend on each other", map[string]string{disk: crate("disk", `web = { path = "../web" }`)}, []string{"isolate crates/adapters/disk/Cargo.toml"}},
		{"crate outside every layer", map[string]string{ // Cargo adds it to the workspace
			disk: crate("disk", `tool = { path = "../../../tool" }`), "tool/Cargo.toml": crate("tool"), "tool/src/lib.rs": "",
		}, []string{"import crates/adapters/disk/Cargo.toml", "layout tool/Cargo.toml", "layout tool/src/lib.rs"}},

		// Third-party crates.
		{"crate where none is allowed", map[string]string{toml: crate("domain", `serde = "1"`)}, []string{"import crates/domain/Cargo.toml"}},
		{"crate that is not listed", map[string]string{"crates/app/Cargo.toml": crate("app", `serde = "1"`)}, []string{"import crates/app/Cargo.toml"}},
		{"crate for tests in other code", map[string]string{"crates/app/Cargo.toml": crate("app", `tokio = "1"`)}, []string{"import crates/app/Cargo.toml"}},
		{"confined crate", map[string]string{disk: crate("disk", `axum = "0.8"`)}, []string{"confine crates/adapters/disk/Cargo.toml"}},
		{"confined crate under another name", map[string]string{disk: crate("disk", `web = { version = "0.8", package = "axum" }`)}, []string{"confine crates/adapters/disk/Cargo.toml"}},
		{"unused confine entry", map[string]string{"crates/adapters/web/Cargo.toml": crate("web")}, []string{"config northstar.yaml"}},

		// The standard library.
		{"confined module", map[string]string{domain: "use std::fs;"}, []string{"confine crates/domain/src/x.rs:1"}},
		{"item of a confined module", map[string]string{domain: "\nfn a() { std::fs::read(b); }"}, []string{"confine crates/domain/src/x.rs:2"}},
		{"confined item", map[string]string{domain: "use std::net::{IpAddr, TcpStream};"}, []string{"confine crates/domain/src/x.rs:1"}},
		{"module of a confined item", map[string]string{domain: "use std::net;"}, []string{"confine crates/domain/src/x.rs:1"}},
		{"glob", map[string]string{domain: "use std::net::*;"}, []string{"confine crates/domain/src/x.rs:1"}},
		{"std under another name", map[string]string{domain: "use std as s;"}, []string{"confine crates/domain/src/x.rs:1", "confine crates/domain/src/x.rs:1"}},
		{"similar name", map[string]string{domain: "use std::fs_other;"}, nil},
		{"in tests, benches, examples, and build scripts", map[string]string{
			"crates/domain/tests/x.rs": "use std::fs;", "crates/domain/build.rs": "use std::fs;",
		}, []string{"confine crates/domain/build.rs:1", "confine crates/domain/tests/x.rs:1"}},

		// Ways around the dependencies.
		{"module by path", map[string]string{domain: `#[path = "../../app/src/lib.rs"] mod app;`}, []string{"layout crates/domain/src/x.rs:1"}},
		{"module by absolute path", map[string]string{domain: `#[path = "/x.rs"] mod app;`}, []string{"layout crates/domain/src/x.rs:1"}},
		{"module with another extension", map[string]string{domain: `#[path = "x.txt"] mod x;`}, []string{"layout crates/domain/src/x.rs:1"}},
		{"module by path within the crate", map[string]string{domain: "#[path = \"y.rs\"] mod y;\n#[path = \"../tests/z.rs\"] mod z;"}, nil},
		{"module by path out of the crate and back", map[string]string{domain: `#[path = "../../domain/src/y.rs"] mod y;`}, []string{"layout crates/domain/src/x.rs:1"}},
		{"module by path of Windows", map[string]string{domain: "#[path = r\"..\\..\\app\\src\\lib.rs\"] mod a;\n#[path = \"C:a.rs\"] mod b;"}, []string{"layout crates/domain/src/x.rs:1", "layout crates/domain/src/x.rs:2"}},
		{"library with another extension", map[string]string{toml: crate("domain") + "[lib]\npath = \"src/lib.txt\"\n", "crates/domain/src/lib.txt": ""}, []string{"layout crates/domain/Cargo.toml"}},
		{"procedural macro in an inner layer", map[string]string{toml: crate("domain") + "[lib]\nproc-macro = true\n"}, []string{"layout crates/domain/Cargo.toml"}},
		{"build script that moves generated code", map[string]string{"crates/domain/build.rs": `fn main() { println!("cargo::rustc-env=OUT_DIR=../app/src"); }`}, []string{"layout crates/domain/build.rs:1"}},
		{"settings that move generated code", map[string]string{".cargo/config.toml": "[env]\nOUT_DIR = { value = \"crates/app/src\", relative = true }\n"}, []string{"layout .cargo/config.toml"}},
		{"own crate from elsewhere", map[string]string{disk: crate("disk", `web = { git = "https://example.com/orders" }`)}, []string{"import crates/adapters/disk/Cargo.toml"}},
		{"include", map[string]string{domain: `include!("../../app/src/lib.rs");`}, []string{"layout crates/domain/src/x.rs:1"}},
		{"include computed", map[string]string{domain: `include!(concat!("../../app", "/src/lib.rs"));`}, []string{"layout crates/domain/src/x.rs:1"}},
		{"include generated code", map[string]string{domain: `include!(concat!(env!("OUT_DIR"), "/x.rs"));`}, nil},
		{"library from another crate", map[string]string{toml: crate("domain") + "[lib]\npath = \"../app/src/lib.rs\"\n"}, []string{"layout crates/domain/Cargo.toml"}},
		{"patched crate", map[string]string{"Cargo.toml": rustWorkspace + "[patch.crates-io]\nuuid = { path = \"crates/adapters/web\" }\n"}, []string{"layout Cargo.toml"}},
		{"patched crate in the settings of Cargo", map[string]string{".cargo/config.toml": "[patch.crates-io]\nuuid = { path = \"crates/adapters/web\" }\n"}, []string{"layout .cargo/config.toml"}},
		{"patched crate in included settings", map[string]string{
			".cargo/config.toml": "include = [\"a.toml\", { path = \"b.toml\", optional = true }]\n",
			".cargo/a.toml":      "", ".cargo/b.toml": "[patch.crates-io]\nuuid = { path = \"crates/adapters/web\" }\n",
		}, []string{"layout .cargo/b.toml"}},
		{"replaced crate", map[string]string{"Cargo.toml": rustWorkspace + "[replace]\n\"uuid:1.0.0\" = { path = \"crates/adapters/web\" }\n"}, []string{"layout Cargo.toml"}},
		{"patched crate in old settings", map[string]string{".cargo/config": "[patch.crates-io]\nuuid = { path = \"crates/adapters/web\" }\n"}, []string{"layout .cargo/config"}},
		{"patched crate from elsewhere", map[string]string{".cargo/config.toml": "[patch.crates-io]\nuuid = { path = \"../uuid\" }\n"}, nil},
		{"overridden crate", map[string]string{".cargo/config.toml": "paths = [\"crates/adapters/web\"]\n"}, []string{"layout .cargo/config.toml"}},

		// Layout.
		{"code outside every layer", map[string]string{"scripts/x.rs": ""}, []string{"layout scripts/x.rs"}},
		{"crate outside every layer in the workspace", map[string]string{
			"Cargo.toml": strings.Replace(rustWorkspace, "[\"", "[\"tool\", \"", 1), "tool/Cargo.toml": crate("tool"), "tool/src/lib.rs": "",
		}, []string{"layout tool/Cargo.toml", "layout tool/src/lib.rs"}},
		{"separate project", map[string]string{"tool/Cargo.toml": crate("tool") + "[workspace]\n", "tool/src/lib.rs": "use std::fs;"}, nil},
		{"crate that is not in the workspace", map[string]string{
			"Cargo.toml": rustWorkspace + "exclude = [\"crates/domain/inner\"]\n", "crates/domain/inner/Cargo.toml": crate("inner"), "crates/domain/inner/src/lib.rs": "",
		}, []string{"layout crates/domain/inner"}},
		{"file that belongs to no crate", map[string]string{"crates/adapters/x.rs": ""}, []string{"layout crates/adapters/x.rs"}},
		{"other build directory", map[string]string{"old/CACHEDIR.TAG": "", "old/x.rs": "use std::fs;"}, nil},
		{"unfinished comment", map[string]string{domain: "/*"}, []string{"syntax crates/domain/src/x.rs"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			m := rustManifest()
			expect(t, rustFiles(t, m, tt.files), m, tt.want...)
		})
	}
}

func TestRustLinks(t *testing.T) {
	m := rustManifest()
	root := rustFiles(t, m, map[string]string{"crates/domain/src/impl.txt": "use std::fs;"})
	link(t, "impl.txt", filepath.Join(root, "crates", "domain", "src", "x.rs"))
	link(t, filepath.Join("..", "..", "app", "src"), filepath.Join(root, "crates", "domain", "src", "app"))
	expect(t, root, m, "layout crates/domain/src/app", "layout crates/domain/src/x.rs")
}

func TestRustLinksWithoutCode(t *testing.T) {
	m := rustManifest()
	root := rustFiles(t, m, map[string]string{"store/a/index.js": "", "store/b/c/x.rs": ""})
	ui := filepath.Join(root, "crates", "adapters", "web", "ui")
	if err := os.MkdirAll(ui, 0o750); err != nil {
		t.Fatal(err)
	}
	link(t, filepath.Join(root, "store", "a"), filepath.Join(ui, "a"))
	link(t, filepath.Join(root, "store", "a", "index.js"), filepath.Join(root, "store", "a", "bin"))
	link(t, filepath.Join(root, "store", "a"), filepath.Join(root, "store", "a", "loop"))
	expect(t, root, m, "layout store/b/c/x.rs")
	link(t, filepath.Join(root, "store", "b"), filepath.Join(root, "store", "a", "b"))
	expect(t, root, m, "layout crates/adapters/web/ui/a", "layout store/b/c/x.rs")
}

func TestRustFailsWhenItCannotCheck(t *testing.T) {
	for name, content := range map[string]string{
		"no Cargo.toml": "", "broken Cargo.toml": "[", "no code": "[workspace]\n",
	} {
		t.Run(name, func(t *testing.T) {
			m := rustManifest()
			root := rustFiles(t, m, nil)
			file := filepath.Join(root, "Cargo.toml")
			if err := os.Remove(file); err != nil {
				t.Fatal(err)
			}
			if content != "" {
				write(t, root, "Cargo.toml", content)
			}
			if name == "no code" {
				if err := os.RemoveAll(filepath.Join(root, "crates")); err != nil {
					t.Fatal(err)
				}
				m.Layers = nil
				m.Confine = nil
			}
			if violations, err := Run(t.Context(), root, m); err == nil {
				t.Errorf("no error, violations = %v", violations)
			}
		})
	}
}

func TestRustCrateOutsideTheProject(t *testing.T) {
	m := rustManifest()
	other := t.TempDir()
	write(t, other, "Cargo.toml", crate("other"))
	write(t, other, "src/lib.rs", "")
	root := rustFiles(t, m, map[string]string{
		"crates/adapters/disk/Cargo.toml": crate("disk", "other = { path = '"+other+"' }"),
	})
	expect(t, root, m) // like any other crate, which this layer may use
	write(t, root, "crates/domain/Cargo.toml", crate("domain", "other = { path = '"+other+"' }"))
	expect(t, root, m, "import crates/domain/Cargo.toml")
}

func TestRustAllowsAnyCrateForTests(t *testing.T) {
	m := rustManifest()
	m.Layers["domain"] = manifest.Layer{Path: "crates/domain", TestExternal: []string{"*"}}
	expect(t, rustFiles(t, m, map[string]string{"crates/domain/Cargo.toml": crate("domain", "[dev-dependencies]", `serde = "1"`)}), m)
}

// The project can be part of a larger workspace, whose settings count too.
func TestRustInsideWorkspace(t *testing.T) {
	m := rustManifest()
	inner := rustFiles(t, m, map[string]string{"target/CACHEDIR.TAG": ""})
	outer := t.TempDir()
	if err := os.Remove(filepath.Join(inner, "Cargo.toml")); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(outer, "orders")
	if err := os.Rename(inner, root); err != nil {
		t.Fatal(err)
	}
	write(t, outer, "other/Cargo.toml", crate("other", `serde = "1"`))
	write(t, outer, "other/src/lib.rs", "use std::fs;")
	workspace := "[workspace]\nresolver = \"3\"\nmembers = [\"other\", \"orders/crates/domain\", \"orders/crates/app\", \"orders/crates/adapters/*\", \"orders/crates/main\"]\n"
	write(t, outer, "Cargo.toml", workspace)
	expect(t, root, m)
	write(t, outer, "Cargo.toml", workspace+"[patch.crates-io]\nuuid = { path = \"orders/crates/adapters/web\" }\n")
	expect(t, root, m, "layout ../Cargo.toml")
}

func TestRustProjectInAnotherCase(t *testing.T) {
	m := rustManifest()
	parent := t.TempDir()
	if err := os.Rename(rustFiles(t, m, nil), filepath.Join(parent, "orders")); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(parent, "ORDERS")
	if _, err := os.Stat(root); err != nil {
		t.Skip("file names are case-sensitive here")
	}
	expect(t, root, m)
}
