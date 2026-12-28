package check

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lein3000zzz/project-northstar/internal/manifest"
)

func tsManifest() *manifest.Manifest {
	return &manifest.Manifest{
		Schema: 1, Language: "typescript", Architecture: "hexagonal", Guard: manifest.GuardFull,
		Layers: map[string]manifest.Layer{
			"domain":   {Path: "src/domain"},
			"app":      {Path: "src/app", MayImport: []string{"domain"}, External: []string{"@scope/lib"}},
			"adapters": {Path: "src/adapters", MayImport: []string{"domain", "app"}, External: []string{"*"}, Isolate: true},
			"main":     {Path: "src/main", MayImport: []string{"*"}, External: []string{"*"}},
		},
		Confine: map[string][]string{"node:http": {"src/adapters/web"}, "fastify": {"src/adapters/web"}},
	}
}

const tsPackage = `{"name": "demo", "dependencies": {"fastify": "5", "@scope/lib": "1"}}`

func tsFiles(t *testing.T, m *manifest.Manifest, files map[string]string) string {
	t.Helper()
	return writeProject(t, m, map[string]string{
		"package.json":            tsPackage,
		"vitest.config.ts":        "import \"vitest\";\n",
		"src/domain/task.ts":      "import path from \"path\";\nexport type Task = string;\n",
		"src/app/tasks.ts":        "import type { Task } from \"../domain/task.ts\";\nimport \"@scope/lib/sub\";\n",
		"src/adapters/web/a.ts":   "import fastify from \"fastify\";\nimport http from \"http\";\nimport \"../../app/tasks\";\n",
		"src/adapters/disk/a.ts":  "import \"other\";\n",
		"src/adapters/disk/b.tsx": "import { a } from \"./a.js\";\nexport const b = <p>Don't</p>;\n",
		"src/main/index.ts":       "import \"../adapters/web/a.ts\";\nawait import(process.argv[2]);\n",
		"node_modules/x/index.js": "import \"fastify\";\n",
		"dist/main.js":            "import \"fastify\";\n",
	}, files)
}

func TestTypeScriptRules(t *testing.T) {
	const domain, web = "src/domain/x.ts", "src/adapters/web/x.ts"
	tests := []struct {
		name  string
		files map[string]string
		want  []string // "rule file:line"
	}{
		{"clean", nil, nil},

		// Imports between layers, in every form.
		{"value", map[string]string{domain: `import { a } from "../app/tasks.ts"; a();`}, []string{"import src/domain/x.ts:1"}},
		{"unused", map[string]string{domain: `import { a } from "../app/tasks.ts";`}, []string{"import src/domain/x.ts:1"}},
		{"type", map[string]string{domain: "\nimport type { a } from \"../app/tasks.ts\";"}, []string{"import src/domain/x.ts:2"}},
		{"type expression", map[string]string{domain: `type A = import("../app/tasks.ts").A;`}, []string{"import src/domain/x.ts:1"}},
		{"export", map[string]string{domain: `export type * from "../app/tasks.ts";`}, []string{"import src/domain/x.ts:1"}},
		{"dynamic", map[string]string{domain: `await import("../app/tasks.ts");`}, []string{"import src/domain/x.ts:1"}},
		{"require", map[string]string{"src/domain/x.cjs": `require("../app/tasks.ts");`}, []string{"import src/domain/x.cjs:1"}},
		{"computed", map[string]string{domain: "await import(`../${a}/tasks.ts`);"}, []string{"import src/domain/x.ts:1"}},
		{"escaped", map[string]string{domain: `import "../\x61pp/tasks.ts";`}, []string{"import src/domain/x.ts:1"}},
		{"without extension", map[string]string{domain: `import "../app/tasks";`}, []string{"import src/domain/x.ts:1"}},
		{"of a directory", map[string]string{domain: `import "../app";`, "src/app/index.ts": ""}, []string{"import src/domain/x.ts:1"}},
		{"missing file", map[string]string{domain: `import "../app/later.ts";`}, []string{"import src/domain/x.ts:1"}},
		{"missed by the scanner", map[string]string{domain: "if (a) /`/.test(b);\nimport(\"../app/tasks.ts\");"}, []string{"import src/domain/x.ts"}},
		{"in JavaScript", map[string]string{"src/domain/x.js": `import "../app/tasks.ts";`}, []string{"import src/domain/x.js:1"}},
		{"in a declaration file", map[string]string{"src/domain/x.d.ts": `import type { a } from "../app/tasks.ts";`}, []string{"import src/domain/x.d.ts:1"}},
		{"in a hidden directory", map[string]string{"src/domain/.x/x.ts": `import "../../app/tasks.ts";`}, []string{"import src/domain/.x/x.ts:1"}},

		// Detours.
		{"alias in tsconfig.json", map[string]string{
			"tsconfig.json": `{"compilerOptions": {"paths": {"@/*": ["./src/*"]}}}`, domain: `import type { a } from "@/app/tasks.ts";`,
		}, []string{"import src/domain/x.ts:1"}},
		{"alias in package.json", map[string]string{
			"package.json": strings.Replace(tsPackage, "{", `{"imports": {"#app/*": "./src/app/*"},`, 1), domain: `import "#app/tasks.ts";`,
		}, []string{"import src/domain/x.ts:1"}},
		{"alias to nowhere", map[string]string{web: `import "#x";`}, []string{"import src/adapters/web/x.ts:1"}},
		{"the project by name", map[string]string{web: `import "demo/src/main/index.ts";`}, []string{"import src/adapters/web/x.ts:1"}},
		{"local package", map[string]string{
			"package.json": strings.Replace(tsPackage, `"5"`, `"5", "local": "file:./local"`, 1), web: `import "local";`,
		}, []string{"import src/adapters/web/x.ts:1"}},
		{"workspace package", map[string]string{
			"packages/a/package.json": `{"name": "@demo/a"}`, "packages/a/index.ts": "", web: `import "@demo/a";`,
		}, []string{"import src/adapters/web/x.ts:1"}},
		{"renamed package", map[string]string{
			"package.json": strings.Replace(tsPackage, `"5"`, `"5", "web": "npm:fastify@5"`, 1), "src/adapters/disk/x.ts": `import "web";`,
		}, []string{"confine src/adapters/disk/x.ts:1"}},
		{"package by path", map[string]string{
			"node_modules/fastify/index.js": "", "src/adapters/disk/x.ts": `import "../../../node_modules/fastify/index.js";`,
		}, []string{"confine src/adapters/disk/x.ts:1"}},
		{"URL", map[string]string{web: `import "data:text/javascript,1";`}, []string{"import src/adapters/web/x.ts:1"}},
		{"absolute path", map[string]string{web: `import "/src/main/index.ts";`}, []string{"import src/adapters/web/x.ts:1"}},
		{"outside the project", map[string]string{web: `import "../../../../x.ts";`}, []string{"import src/adapters/web/x.ts:1"}},

		// Packages.
		{"package where none is allowed", map[string]string{domain: `import "@scope/lib";`}, []string{"import src/domain/x.ts:1"}},
		{"package that is not listed", map[string]string{"src/app/x.ts": `import "@scope/library";`}, []string{"import src/app/x.ts:1"}},
		{"confined package", map[string]string{"src/adapters/disk/x.ts": `import type { A } from "fastify/types";`}, []string{"confine src/adapters/disk/x.ts:1"}},
		{"confined module", map[string]string{domain: `import "http";`}, []string{"confine src/domain/x.ts:1"}},
		{"confined module by full name", map[string]string{domain: `import "node:http";`}, []string{"confine src/domain/x.ts:1"}},
		{"other module of Node", map[string]string{domain: `import "node:crypto";`}, nil},

		// Isolated layers.
		{"parts import each other", map[string]string{web: `import "../disk/a.ts";`}, []string{"isolate src/adapters/web/x.ts:1"}},
		{"parts share code through the root", map[string]string{"src/adapters/x.ts": `import "./disk/a.ts";`}, []string{"isolate src/adapters/x.ts:1"}},
		{"part uses the root", map[string]string{"src/adapters/x.ts": "", web: `import "../x.ts";`}, nil},

		// Layout.
		{"code outside every layer", map[string]string{"src/helpers/x.ts": ""}, []string{"layout src/helpers/x.ts"}},
		{"code beside the layers", map[string]string{"src/x.ts": "", domain: `import "../x.ts";`}, []string{"import src/domain/x.ts:1", "layout src/x.ts"}},
		{"import of tool settings", map[string]string{web: `import "../../../vitest.config.ts";`}, []string{"import src/adapters/web/x.ts:1"}},
		{"import of built code", map[string]string{web: `import "../../../dist/main.js";`}, []string{"import src/adapters/web/x.ts:1"}},
		{"packages inside a layer", map[string]string{"src/domain/node_modules/x/index.js": ""}, []string{"layout src/domain/node_modules"}},
		{"package.json around the layers", map[string]string{"src/package.json": `{"name": "inner"}`, domain: `import "http";`}, []string{"confine src/domain/x.ts:1"}},

		{"syntax error does not hide the rest", map[string]string{domain: "import {", "src/domain/y.ts": `import "http";`}, []string{"confine src/domain/y.ts:1", "syntax src/domain/x.ts:1"}},
		{"same name, different extension", map[string]string{"src/domain/task.js": "export {};"}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			m := tsManifest()
			expect(t, tsFiles(t, m, tt.files), m, tt.want...)
		})
	}
}

func TestTypeScriptLinks(t *testing.T) {
	m := tsManifest()
	root := tsFiles(t, m, map[string]string{"src/domain/impl.txt": `import "http";`, "elsewhere/package.json": "{}", "elsewhere/x.ts": ""})
	link(t, "impl.txt", filepath.Join(root, "src", "domain", "x.ts"))
	link(t, filepath.Join(root, "elsewhere"), filepath.Join(root, "src", "domain", "dir"))
	expect(t, root, m, "layout src/domain/dir", "layout src/domain/x.ts")
}

func TestTypeScriptUnusedConfineEntry(t *testing.T) {
	m := tsManifest()
	m.Confine = map[string][]string{"fastfy": {"src/main"}}
	expect(t, tsFiles(t, m, nil), m, "config northstar.yaml")
}

func TestTypeScriptFailsWhenItCannotCheck(t *testing.T) {
	for name, change := range map[string]func(root string) error{
		"no package.json": func(root string) error { return os.Remove(filepath.Join(root, "package.json")) },
		"no code":         func(root string) error { return os.RemoveAll(filepath.Join(root, "src")) },
		"broken package.json": func(root string) error {
			return os.WriteFile(filepath.Join(root, "package.json"), []byte("{"), 0o600)
		},
	} {
		t.Run(name, func(t *testing.T) {
			m := tsManifest()
			root := tsFiles(t, m, nil)
			if err := change(root); err != nil {
				t.Fatal(err)
			}
			if violations, err := Run(t.Context(), root, m); err == nil {
				t.Errorf("no error, violations = %v", violations)
			}
		})
	}
}
