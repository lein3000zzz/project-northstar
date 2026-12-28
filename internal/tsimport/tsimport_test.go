package tsimport

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestFind(t *testing.T) {
	tests := []struct {
		name, source string
		want         []string // "line path", with "?" for a computed path
	}{
		{"default", `import a from "a";`, []string{"1 a"}},
		{"named over lines", "import {\n  a,\n  b as c,\n} from 'x'", []string{"4 x"}},
		{"namespace", `import * as a from "a"`, []string{"1 a"}},
		{"default and named", `import a, { b } from "a"`, []string{"1 a"}},
		{"side effect", `import "a"`, []string{"1 a"}},
		{"type", `import type { A } from "a"`, []string{"1 a"}},
		{"inline type", `import { type A } from "a"`, []string{"1 a"}},
		{"import equals", `import a = require("a")`, []string{"1 a"}},
		{"attributes", `import a from "a.json" with { type: "json" }`, []string{"1 a.json"}},
		{"string names", `import { "a-b" as c } from "a"`, []string{"1 a"}},
		{"named from", `import from from "a"`, []string{"1 a"}},
		{"no spaces", `import{a}from"a";import"b"`, []string{"1 a", "1 b"}},
		{"no semicolons", "import a from 'a'\nimport b from 'b'", []string{"1 a", "2 b"}},
		{"comment inside", `import /* x */ a from /* "y" */ "a"`, []string{"1 a"}},

		{"export all", `export * from "a"`, []string{"1 a"}},
		{"export all as", `export * as a from "a"`, []string{"1 a"}},
		{"export named", `export { a } from "a"`, []string{"1 a"}},
		{"export type", `export type { A } from "a"; export type * from "b"`, []string{"1 a", "1 b"}},
		{"export local", "export { a }\nconst from = 1, x = \"a\"", nil},
		{"export type alias", `export type A = { from: "a" }`, nil},

		{"dynamic", `const a = await import("a")`, []string{"1 a"}},
		{"dynamic with options", `import("a", { with: {} })`, []string{"1 a"}},
		{"dynamic template", "import(`a`)", []string{"1 a"}},
		{"import type expression", `let a: import("a").A`, []string{"1 a"}},
		{"spread", `[...require("a")]`, []string{"1 a"}},
		{"computed", "import(`a/${b}`); require('a' + b); import(a)", []string{"1 ?", "1 ?", "1 ?"}},
		{"indirect", `require.call(null, "a"); require?.("b"); require.resolve("c")`, []string{"1 ?", "1 ?"}},
		{"computed in odd places", "try { require(a) } catch {}\nb ? import(c) : d\ne(require(f.g))", []string{"1 ?", "2 ?", "3 ?"}},
		{"untyped methods", "class A { require(a) { } async import({ b }) { } import(...c) { } }", nil},
		{"methods", "interface A { import(a: string): B; require?: C }\nclass D { async import(a) {} require() {} }", nil},
		{"escaped", `import "\x61\u0062\u{63}"`, []string{"1 abc"}},
		{"references", "/// <reference path=\"a.ts\" />\n/// <reference resolution-mode=\"import\" types='b' />", []string{"1 ./a.ts", "2 b"}},

		{"not imports", `import.meta.url; x.import("a"); x.require("b"); ({ import: "c" })`, nil},
		{"in a string", `const a = 'import "a"'`, nil},
		{"in a comment", "// import 'a'\n/* import 'b' */", nil},
		{"in a template", "`import 'a' ${import('b')} ${`${require('c')}`} import 'd'`", []string{"1 b", "1 c"}},
		{"in a regular expression", `const a = /import "a"/; b.replace(/["'/[]/g, ""); import("c")`, []string{"1 c"}},
		{"after a division", `a = b / c; import("d"); e = f / g`, []string{"1 d"}},
		{"after an apostrophe in JSX", "<p>Don't</p>\nimport('a')", []string{"2 a"}},
		{"after objects in a template", "`${ { a: { b: 1 } }.a }`; import('c')", []string{"1 c"}},
		{"after a line continuation", "const a = 'x\\\ny'\nimport 'b'", []string{"3 b"}},
		{"after a script header", "#!/usr/bin/env node\nimport 'a'", []string{"2 a"}},
		{"after a regular expression behind a condition", "if (a) /`/.test(b);\nimport type { c } from 'c'", []string{"2 c"}},
		{"after a regular expression behind a block", "if (a) {}\n/`/.test(b);\nimport type { c } from 'c'", []string{"3 c"}},
		{"after a division by a call", "a = (b) / 2; import('c'); d = (e) / 2", []string{"1 c"}},
		{"after other line ends", "// a\rimport 'b' // c\u2028import 'd'", []string{"1 b", "1 d"}},
		{"after other divisions", "a! / 2; b++ / 2; c.of / 2; ({}) / 2; ({ d: 1 } / 2) // `\nimport type { c } from 'c'\n// `", []string{"2 c"}},
		{"after other regular expressions", "export default /`/\nfor await (a of b) /`/.test(a)\nif (a </`/) {}\nimport type { c } from 'c'", []string{"4 c"}},
		{"after a number with a dot", "a = 1.\nimport type { c } from 'c'", []string{"2 c"}},
		{"private methods", `this.#require("a"); this.#import("b")`, nil},
		{"own function", "function require(a) { return a }\nrequire('b')", nil},
		{"module.require", "module.require('a'); module.require(b); x.require('c')", []string{"1 a", "1 ?"}},
		{"several references", `/// <reference no-default-lib="a>b" types="c" />`, []string{"1 c"}},
		{"many without an end", strings.Repeat("import a ", 100_000), nil},
		{"unfinished", "import {", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got []string
			imports, _ := Find(tt.source, strings.Contains(tt.name, "JSX"))
			for _, i := range imports {
				got = append(got, fmt.Sprintf("%d %s", i.Line, orComputed(i.Path)))
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestFindReportsCutSource(t *testing.T) {
	for source, want := range map[string]bool{"import 'a'": true, "a = `b`": true, "a = `b": false, "a = `b${c}`": true, "a = `b${c}": false, "/* a": false} {
		if _, complete := Find(source, false); complete != want {
			t.Errorf("Find(%q) complete = %v, want %v", source, complete, want)
		}
	}
}

func orComputed(path string) string {
	if path == "" {
		return "?"
	}
	return path
}

func FuzzFind(f *testing.F) {
	f.Add("import a from 'a'; `${{}}`; /x/")
	f.Fuzz(func(_ *testing.T, source string) { Find(source, true); Find(source, false) }) // must end, without a panic
}
