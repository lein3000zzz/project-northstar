package rustsource

import (
	"fmt"
	"slices"
	"testing"
)

func TestRead(t *testing.T) {
	tests := []struct {
		name, source string
		want         []string // "line path", or "line <file>" for inclusions
	}{
		{"use", "use std::fs;", []string{"1 std::fs"}},
		{"use an item", "use std::net::IpAddr;", []string{"1 std::net::IpAddr"}},
		{"use from the root", "use ::std::fs;", []string{"1 std::fs"}},
		{"tree", "use std::{\n  io,\n  net::{self as n, TcpStream},\n};", []string{"2 std::io", "3 std::net", "3 std::net::TcpStream"}},
		{"tree with new names", "use std::{fs as a, io::{Read as _, Write}};", []string{"1 std::fs", "1 std::io::Read", "1 std::io::Write"}},
		{"outer tree", "use {std::fs, std::{env}};", []string{"1 std::fs", "1 std::env"}},
		{"glob", "use std::net::*; use std::*;", []string{"1 std::net", "1 std"}},
		{"renamed", "use std as s;", []string{"1 std"}},
		{"renamed crate", "extern crate std as s;", []string{"1 std"}},
		{"public", "pub use std::fs;", []string{"1 std::fs"}},
		{"raw identifier", "use r#std::r#fs;", []string{"1 std::fs"}},
		{"expression", "fn a() { std::fs::read(x)?; }", []string{"1 std::fs::read"}},
		{"type", "fn a() -> std::io::Result<std::fs::File> {}", []string{"1 std::io::Result", "1 std::fs::File"}},
		{"type arguments", "std::mem::size_of::<std::fs::File>()", []string{"1 std::mem::size_of", "1 std::fs::File"}},
		{"in a macro", "m!(std::fs); macro_rules! a { ($b:ident) => { std::$b::c } }", []string{"1 std::fs", "1 std"}},
		{"after spaces", "std :: /* x */ fs", []string{"1 std::fs"}},

		{"std alone", "pub use ::std; pub use std; use {a, std};", []string{"1 std", "1 std", "1 std"}},
		{"std handed on", "m!(std); m!(a, { std });", []string{"1 std", "1 std"}},
		{"std of this crate", "use crate::std::fs; self::std::env::var(a); super::std::fs", []string{"1 std::fs", "1 std::env::var", "1 std::fs"}},
		{"std as a variable", "let a = std as f64; println!(\"{}\", std); assert!(std > 1.0); f(std);", nil},
		{"std after a range", "0..std::env::args(); a[..::std::fs::b]; a.std; b.std::c", []string{"1 std::env::args", "1 std::fs::b"}},
		{"std after a lifetime", "fn a<'b>(c: &'b ::std::fs::File) {}", []string{"1 std::fs::File"}},
		{"std declared", "extern crate std;", nil},
		{"macros of std", `std::env!("A"); std::println!("b");`, nil},
		{"invisible white space", "std\u200E::\u200Ffs", []string{"1 std::fs"}},
		{"after a script header", "#!/usr/bin/env /*\nuse std::fs;\n// */", []string{"2 std::fs"}},
		{"after an attribute of the file", "#![allow(a)] use std::fs;", []string{"1 std::fs"}},
		{"after an attribute of the file with a comment", "#! /* a\n*/ [allow(b)] use std::fs;", []string{"2 std::fs"}},
		{"not std", "a::std::fs; a.std; let std = 1; f(std); my_std::fs; #[cfg(feature = \"std\")]", nil},
		{"in strings", `let a = "std::fs"; let b = r#"std::fs " "#; let c = b"std::fs"; let d = c"std::fs";`, nil},
		{"in comments", "// std::fs\n/* std::fs /* std::fs */ std::fs */ /// std::fs\n", nil},
		{"after characters", `let a = '"'; let b = '\''; let c = b'"'; let d = '\u{22}'; std::fs`, []string{"1 std::fs"}},
		{"after lifetimes", "fn a<'a>(b: &'a str) {} impl<'std> C<'std> {} std::fs", []string{"1 std::fs"}},
		{"after a quote in a raw string", "r##\"\"#\"##; std::fs", []string{"1 std::fs"}},

		{"after a suffix", `m!("a"r#"b"); std::fs; m!(""#); m!('a'r#"b"); std::env`, []string{"1 std::fs", "1 std::env"}},
		{"module path", `#[path = "../a.rs"] mod a;`, []string{"1 <../a.rs>"}},
		{"conditional module path", "#[cfg_attr(all(), path = \"../a.rs\")]\nmod a;", []string{"1 <../a.rs>"}},
		{"raw module path", `#[r#path = r"../a.rs"] mod a;`, []string{"1 <../a.rs>"}},
		{"module path with an escape", `#[path = "..\x2fa.rs"] mod a;`, []string{"1 <>"}},
		{"other attributes", `#[utoipa::path(get, path = "/a")] #[serde(rename = "b")] fn path() { let path = "c"; }`, nil},
		{"include", `include!("a.rs"); std::include!["b.rs"]; include! { "c.rs" }`, []string{"1 <a.rs>", "1 <b.rs>", "1 <c.rs>"}},
		{"include generated code", `include!(concat!(env!("OUT_DIR"), "/a.rs"));`, []string{"1 <generated>"}},
		{"include generated code by parts", `include!(concat!(env!("OUT_DIR"), "/", "a.rs",)); include!(concat!(env!("OUT_DIR"), "/.", "./a.rs"))`, []string{"1 <generated>", "1 <>"}},
		{"include computed", `include!(concat!("a", ".rs")); include!(concat!(env!("OUT_DIR"), "/../a.rs"));`, []string{"1 <>", "1 <>"}},
		{"include renamed", "use std::include as i; use std::{include as j};", []string{"1 std::include", "1 std::include", "1 <>", "1 <>"}},
		{"other macros", `include_str!("../a"); include_bytes!("../b"); fn include() {} self.include(); Self::include(1); use crate::{include}; include != 1`, nil},
		{"include handed on", `m!(include, "a.rs");`, []string{"1 <>"}},
		{"module path handed on", `m!(path = "../a.rs"); m! { let path = "b.rs"; } log!(path = "c.rs"); m!(path = "/tasks/{id}"); m!(path = "d.toml");`, []string{"1 <../a.rs>"}},
		{"attribute from a variable", `macro_rules! a { ($b:ident) => { #[$b = "../a.rs"] mod c; } }`, []string{"1 <>"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			found := Read(tt.source)
			var got []string
			for _, u := range found.Uses {
				got = append(got, fmt.Sprintf("%d %s", u.Line, u.Path))
			}
			for _, i := range found.Inclusions {
				if i.Generated {
					i.File = "generated"
				}
				got = append(got, fmt.Sprintf("%d <%s>", i.Line, i.File))
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("got %q, want %q", got, tt.want)
			}
			if !found.Complete {
				t.Error("reported as incomplete")
			}
		})
	}
}

func TestReadReportsCutSource(t *testing.T) {
	for _, source := range []string{"/* a", "/* /* */", `"a`, `r#"a"`} {
		if Read(source).Complete {
			t.Errorf("%q is reported as complete", source)
		}
	}
}

func FuzzRead(f *testing.F) {
	f.Add("use std::{a, b::{c as d}}; include!(\"x\"); r#\"\"# 'a' '\\'' b\"\" #[path = \"y\"]")
	f.Fuzz(func(_ *testing.T, source string) { Read(source) }) // must end, without a panic
}

func TestReadStdAfterAnyKeyword(t *testing.T) {
	for _, keyword := range keywords {
		if got := Read(keyword + " ::std::fs::read(a)").Uses; len(got) != 1 || got[0].Path != "std::fs::read" {
			t.Errorf("after %s: %v", keyword, got)
		}
	}
}

func TestReadProblems(t *testing.T) {
	for source, want := range map[string]int{
		`macro_rules! concat { () => {} }`: 1, `macro_rules! env { () => {} }`: 1, `macro_rules! include { () => {} }`: 1, "use crate::a as include;": 1, "use environment as env;": 0, `println!("cargo::rustc-env=PROTO_OUT_DIR=a")`: 0,
		`println!("cargo::rustc-env=OUT_DIR=a");`: 1, `println!("cargo::rustc-env=OUT_DIR=a\n");`: 1, `r"OUT_DIR=a"`: 1,
		`macro_rules! a { () => { concat!("b") } }`: 0, `env!("OUT_DIR")`: 0, "use std::env;": 0,
	} {
		if got := Read(source).Problems; len(got) != want {
			t.Errorf("%s: problems = %v, want %d", source, got, want)
		}
	}
}
