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

		{"not std", "a::std::fs; a.std; let std = 1; f(std); my_std::fs; #[cfg(feature = \"std\")]", nil},
		{"in strings", `let a = "std::fs"; let b = r#"std::fs " "#; let c = b"std::fs"; let d = c"std::fs";`, nil},
		{"in comments", "// std::fs\n/* std::fs /* std::fs */ std::fs */ /// std::fs\n", nil},
		{"after characters", `let a = '"'; let b = '\''; let c = b'"'; let d = '\u{22}'; std::fs`, []string{"1 std::fs"}},
		{"after lifetimes", "fn a<'a>(b: &'a str) {} impl<'std> C<'std> {} std::fs", []string{"1 std::fs"}},
		{"after a quote in a raw string", "r##\"\"#\"##; std::fs", []string{"1 std::fs"}},

		{"module path", `#[path = "../a.rs"] mod a;`, []string{"1 <../a.rs>"}},
		{"conditional module path", "#[cfg_attr(all(), path = \"../a.rs\")]\nmod a;", []string{"1 <../a.rs>"}},
		{"raw module path", `#[r#path = r"../a.rs"] mod a;`, []string{"1 <../a.rs>"}},
		{"module path with an escape", `#[path = "..\x2fa.rs"] mod a;`, []string{"1 <>"}},
		{"other attributes", `#[utoipa::path(get, path = "/a")] #[serde(rename = "b")] fn path() { let path = "c"; }`, nil},
		{"include", `include!("a.rs"); std::include!["b.rs"]; include! { "c.rs" }`, []string{"1 std::include", "1 <a.rs>", "1 <b.rs>", "1 <c.rs>"}},
		{"include generated code", `include!(concat!(env!("OUT_DIR"), "/a.rs"));`, []string{"1 <generated>"}},
		{"include computed", `include!(concat!("a", ".rs")); include!(concat!(env!("OUT_DIR"), "/../a.rs"));`, []string{"1 <>", "1 <>"}},
		{"include renamed", "use std::include as i; use std::{include as j};", []string{"1 std::include", "1 std::include", "1 <>", "1 <>"}},
		{"other macros", `include_str!("../a"); include_bytes!("../b"); fn include() {} self.include();`, nil},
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
