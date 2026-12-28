// Package rustsource finds what Rust source reaches besides the crates it
// declares: modules of the standard library, and files pulled in by path.
package rustsource

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Use is a path into the standard library, such as "std::net::TcpStream". A
// glob or a renamed module ends at that module, because it can lead anywhere
// below.
type Use struct {
	Path string
	Line int
}

// Inclusion is source code pulled in from a file that is not a normal module.
type Inclusion struct {
	// File is relative to the directory of the source file, or empty if it
	// cannot be told.
	File string
	// Generated means the file is one that the build script wrote.
	Generated bool
	Line      int
}

// Source is what a file says.
type Source struct {
	Uses       []Use
	Inclusions []Inclusion
	// Problems are other things that could hide code.
	Problems []Problem
	// Complete is false if the source ends inside a string or comment, which
	// means that something may be missing.
	Complete bool
}

// Problem is something that makes the rest of the result unreliable.
type Problem struct {
	Text string
	Line int
}

type kind int

const (
	word kind = iota
	text      // a string literal
	other
)

type token struct {
	kind  kind
	value string
	line  int
}

func (t token) is(value string) bool { return t.kind != text && t.value == value }

// Read scans source.
func Read(source string) Source {
	l := lexer{source: source, line: 1, complete: true}
	l.run()
	r := reader{tokens: l.tokens}
	r.found.Problems = l.problems
	r.findMacros()
	for i := range r.tokens {
		r.at(i)
	}
	r.found.Complete = l.complete
	return r.found
}

type reader struct {
	tokens []token
	macros []string // for each token, the macro whose arguments it is in
	found  Source
}

func (r *reader) get(i int) token {
	if i < 0 || i >= len(r.tokens) {
		return token{kind: other}
	}
	return r.tokens[i]
}

func (r *reader) at(i int) {
	t, before, next := r.tokens[i], r.get(i-1), r.get(i+1)
	switch {
	case t.kind == word && slices.Contains(trustedMacros, t.value) &&
		((before.is("!") && r.get(i-2).is("macro_rules")) || (before.is("as") && !t.is("env") && r.inUse(i))): // "env" is a likely name for a module
		r.found.Problems = append(r.found.Problems, Problem{
			Text: "this gives " + t.value + "! another meaning, which hides what other code includes; use another name", Line: t.line,
		})
	case t.is("std"):
		// "a::std", "a.std" and "'std" are something else. "::std" is not, and
		// "crate::std" can be the same thing.
		if r.isMember(i) || before.is("'") || (before.is("::") && r.isSegment(i-2)) {
			return
		}
		// Alone, it can be a variable, such as a standard deviation.
		renamed := next.is("as") && before.is("crate")
		if next.is("::") || renamed || r.inUse(i) || r.isPassed(i) {
			r.path(i, nil)
		}
	case t.is("include"):
		ofStd := before.is("::") && isRoot(r.get(i-2))
		switch {
		case r.isMember(i):
		case next.is("!") && isOpening(r.get(i+2)):
			r.include(i)
		case ofStd, r.inUse(i) && r.isUseOfStd(i), r.isPassed(i):
			// Imported or handed on, perhaps under another name.
			r.found.Inclusions = append(r.found.Inclusions, Inclusion{Line: t.line})
		}
	case t.is("path") && next.is("="):
		file := r.get(i + 2)
		passed := r.isPassed(i) && !before.is("let") && !before.is("mut") && !r.isMember(i) && (file.is(`""`) || strings.HasSuffix(file.value, ".rs"))
		if passed || r.isModulePath(i) {
			inclusion := Inclusion{Line: t.line}
			if file.kind == text {
				inclusion.File = file.value
			}
			r.found.Inclusions = append(r.found.Inclusions, inclusion)
		}
	case t.is("$") && r.get(i+2).is("=") && r.isModulePath(i):
		r.found.Inclusions = append(r.found.Inclusions, Inclusion{Line: t.line})
	}
}

// isMember reports whether tokens[i] follows a dot, but not a range.
func (r *reader) isMember(i int) bool { return r.get(i-1).is(".") && !r.get(i-2).is(".") }

// isSegment reports whether tokens[i] is a name in a path, rather than a keyword
// or a lifetime before one.
func (r *reader) isSegment(i int) bool {
	return r.get(i).kind == word && !isKeyword(r.get(i).value) && !r.get(i-1).is("'")
}

// trustedMacros are the ones whose meaning include relies on.
var trustedMacros = []string{"concat", "env", "include"}

func isRoot(t token) bool { return t.is("std") || t.is("core") }

func isOpening(t token) bool { return t.is("(") || t.is("[") || t.is("{") }

// keywords can stand before a path. An identifier there would be part of it.
var keywords = strings.Fields(`
	as async await box break const continue crate do dyn else enum extern false
	final fn for gen if impl in let loop macro match mod move mut override priv pub
	raw ref return safe self static struct super trait true try type typeof union
	unsafe unsized use virtual where while yield`)

func isKeyword(name string) bool { return slices.Contains(keywords, name) }

// plainMacros only compute with their arguments, so names in there are
// variables. Other macros can put a name anywhere, such as into a path.
var plainMacros = strings.Fields(`
	anyhow assert assert_eq assert_ne bail cfg dbg debug debug_assert
	debug_assert_eq debug_assert_ne debug_span ensure eprint eprintln error eyre
	error_span event format format_args format_err info info_span join json log matches panic
	print println select span todo trace trace_span try_join unimplemented
	unreachable vec warn warn_span write writeln`)

func (r *reader) findMacros() {
	r.macros = make([]string, len(r.tokens))
	var outer []string
	current := ""
	for i, t := range r.tokens {
		switch {
		case isOpening(t):
			outer = append(outer, current)
			before := r.get(i - 1)
			switch {
			case before.is("!") && r.get(i-2).kind == word && !isKeyword(r.get(i-2).value):
				current = r.get(i - 2).value
			case before.kind == word && r.get(i-2).is("!") && r.get(i-3).is("macro_rules"):
				current = "macro_rules"
			}
		case (t.is(")") || t.is("]") || t.is("}")) && len(outer) > 0:
			current = outer[len(outer)-1]
			outer = outer[:len(outer)-1]
		}
		r.macros[i] = current
	}
}

// isPassed reports whether tokens[i] is an argument of a macro that could do
// anything with it.
func (r *reader) isPassed(i int) bool {
	return r.macros[i] != "" && !slices.Contains(plainMacros, r.macros[i])
}

// path reads a path or a tree of them, starting at tokens[i], and returns the
// index after it.
func (r *reader) path(i int, parents []string) int {
	segments := slices.Clone(parents)
	line := r.get(i).line
	add := func() { r.found.Uses = append(r.found.Uses, Use{Path: strings.Join(segments, "::"), Line: line}) }
	for {
		t := r.get(i)
		switch {
		case t.kind == word && t.value == "self" && len(segments) > 0:
			add()
			return i + 1
		case t.kind == word:
			segments = append(segments, t.value)
			line = t.line
			i++
			if r.get(i).is("::") {
				i++
				continue
			}
			if !r.get(i).is("!") || !isOpening(r.get(i+1)) { // "std::env!()" is a macro, not the module
				add()
			}
			return i
		case t.is("{"):
			for i++; i < len(r.tokens) && !r.get(i).is("}"); {
				if next := r.get(i); next.is("::") || next.kind == word || next.is("*") || next.is("{") || next.is("$") {
					i = r.path(i, segments)
				} else {
					i++
				}
				for r.get(i).is("as") || (r.get(i).kind == word && r.get(i-1).is("as")) {
					i++ // the new name does not matter
				}
			}
			return i + 1
		case t.is("::"):
			i++
		default: // "*", a variable of a macro, or type arguments
			add()
			return i + 1
		}
	}
}

// useBefore returns the index of the use declaration that tokens[i] is in, or
// -1.
func (r *reader) useBefore(i int) int {
	for j := i - 1; j >= 0; j-- {
		switch t := r.tokens[j]; {
		case t.is("use"):
			return j
		case t.is(";"), t.is("("), t.is(")"), t.is("!"), t.is("="), t.is("."):
			return -1
		}
	}
	return -1
}

func (r *reader) inUse(i int) bool { return r.useBefore(i) >= 0 }

func (r *reader) isUseOfStd(i int) bool {
	return slices.ContainsFunc(r.tokens[max(0, r.useBefore(i)):i], isRoot)
}

// include reads include!(...), starting at tokens[i].
func (r *reader) include(i int) {
	inclusion := Inclusion{Line: r.tokens[i].line}
	argument := i + 3 // after "!" and the bracket
	switch {
	case r.get(argument).kind == text:
		inclusion.File = r.get(argument).value
	case r.get(argument).is("concat") && r.get(argument+3).is("env") && r.get(argument+6).value == "OUT_DIR":
		// include!(concat!(env!("OUT_DIR"), "/", "file.rs"))
		name := ""
		for argument += 8; r.get(argument).is(",") && r.get(argument+1).kind == text; argument += 2 {
			name += r.get(argument + 1).value
		}
		if r.get(argument).is(",") {
			argument++
		}
		inclusion.Generated = r.get(argument).is(")") && !strings.Contains(name, "..")
	}
	r.found.Inclusions = append(r.found.Inclusions, inclusion)
}

// isModulePath reports whether "path = ..." at tokens[i] is the attribute that
// says where a module is, not an argument of another attribute.
func (r *reader) isModulePath(i int) bool {
	depth := 0
	for j := i - 1; j >= 0; j-- {
		switch t := r.tokens[j]; {
		case t.is(")"), t.is("]"):
			depth++
		case t.is("("):
			if depth == 0 {
				return r.get(j - 1).is("cfg_attr")
			}
			depth--
		case t.is("["):
			if depth == 0 {
				return j == i-1 && (r.get(j-1).is("#") || r.get(j-1).is("!"))
			}
			depth--
		case t.is(";"), t.is("{"), t.is("}"):
			return false
		}
	}
	return false
}

type lexer struct {
	source   string
	at, line int
	tokens   []token
	problems []Problem
	complete bool
}

func (l *lexer) run() {
	l.source = strings.TrimPrefix(l.source, "\uFEFF")
	l.skipShebang()
	l.scan(-1)
}

// scan reads tokens until there are limit of them, or all if it is negative.
func (l *lexer) scan(limit int) {
	for l.at < len(l.source) && len(l.tokens) != limit {
		rest := l.source[l.at:]
		r, size := utf8.DecodeRuneInString(rest)
		switch {
		case isSpace(r):
			l.advance(size)
		case strings.HasPrefix(rest, "//"):
			end := strings.IndexByte(rest, '\n')
			if end < 0 {
				end = len(rest)
			}
			l.advance(end)
		case strings.HasPrefix(rest, "/*"):
			l.comment()
		case r == '"':
			l.quoted(0)
		case r == '\'':
			l.character()
		case isStart(r):
			l.word()
		case unicode.IsDigit(r):
			end := strings.IndexFunc(rest, func(r rune) bool { return !isPart(r) })
			if end < 0 {
				end = len(rest)
			}
			l.emit(other, "0", end)
		case strings.HasPrefix(rest, "::"):
			l.emit(other, "::", 2)
		default:
			l.emit(other, rest[:size], size)
		}
	}
}

// isSpace includes two invisible marks that Rust counts as white space.
func isSpace(r rune) bool { return unicode.IsSpace(r) || r == '\u200E' || r == '\u200F' }

// skipShebang skips a first line such as "#!/usr/bin/env x", which Rust ignores
// unless it starts an attribute.
func (l *lexer) skipShebang() {
	rest, ok := strings.CutPrefix(l.source, "#!")
	if !ok {
		return
	}
	inner := lexer{source: rest, line: 1, complete: true}
	inner.scan(1)
	if len(inner.tokens) > 0 && inner.tokens[0].is("[") {
		return
	}
	if end := strings.IndexByte(l.source, '\n'); end >= 0 {
		l.advance(end)
	} else {
		l.advance(len(l.source))
	}
}

func isStart(r rune) bool { return r == '_' || unicode.IsLetter(r) }
func isPart(r rune) bool  { return isStart(r) || unicode.IsDigit(r) || unicode.Is(unicode.Mn, r) }

func (l *lexer) emit(k kind, value string, size int) {
	l.tokens = append(l.tokens, token{kind: k, value: value, line: l.line})
	l.advance(size)
}

// emitLiteral also skips a suffix, such as the one in "a"suffix. Otherwise one
// like r would seem to start another literal.
func (l *lexer) emitLiteral(k kind, value string, size int) {
	l.emit(k, value, size)
	rest := l.source[l.at:]
	if next, _ := utf8.DecodeRuneInString(rest); isStart(next) {
		end := strings.IndexFunc(rest, func(r rune) bool { return !isPart(r) })
		if end < 0 {
			end = len(rest)
		}
		l.advance(end)
	}
}

func (l *lexer) advance(size int) {
	l.line += strings.Count(l.source[l.at:l.at+size], "\n")
	l.at += size
}

// comment skips a block comment. They nest.
func (l *lexer) comment() {
	depth := 0
	rest := l.source[l.at:]
	for i := 0; i < len(rest); i++ {
		switch {
		case strings.HasPrefix(rest[i:], "/*"):
			depth++
			i++
		case strings.HasPrefix(rest[i:], "*/"):
			i++
			if depth--; depth == 0 {
				l.advance(i + 1)
				return
			}
		}
	}
	l.complete = false
	l.advance(len(rest))
}

// word reads an identifier, or a literal that starts like one: r"", b"", br"",
// c"", cr"", b”, and with any number of # after an r.
func (l *lexer) word() {
	rest := l.source[l.at:]
	end := strings.IndexFunc(rest, func(r rune) bool { return !isPart(r) })
	if end < 0 {
		end = len(rest)
	}
	name, after := rest[:end], rest[end:]
	raw := name == "r" || name == "br" || name == "cr"
	hashes := len(after) - len(strings.TrimLeft(after, "#"))
	switch {
	case raw && strings.HasPrefix(after[hashes:], `"`):
		start := end + hashes + 1
		closing := strings.Index(rest[start:], `"`+strings.Repeat("#", hashes))
		if closing < 0 {
			l.complete = false
			l.advance(len(rest))
			return
		}
		l.inspect(rest[start : start+closing])
		l.emitLiteral(text, rest[start:start+closing], start+closing+1+hashes)
	case (name == "b" || name == "c") && strings.HasPrefix(after, `"`):
		l.quoted(end)
	case name == "b" && strings.HasPrefix(after, "'"):
		l.advance(end)
		l.character()
	case name == "r" && hashes == 1 && len(after) > 1:
		l.advance(2) // a raw identifier means the same as the plain one
		if next, _ := utf8.DecodeRuneInString(l.source[l.at:]); isStart(next) {
			start := l.at
			l.at += strings.IndexFunc(l.source[l.at:]+" ", func(r rune) bool { return !isPart(r) })
			l.tokens = append(l.tokens, token{kind: word, value: l.source[start:l.at], line: l.line})
		}
	default:
		l.emit(word, name, end)
	}
}

// inspect looks for a build script that moves the directory of generated code.
func (l *lexer) inspect(value string) {
	before, _, ok := strings.Cut(value, "OUT_DIR=")
	if last, _ := utf8.DecodeLastRuneInString(before); ok && !isPart(last) {
		l.problems = append(l.problems, Problem{
			Text: "this sets OUT_DIR, which hides where included code comes from", Line: l.line,
		})
	}
}

// quoted reads a string whose quote is prefix bytes ahead.
func (l *lexer) quoted(prefix int) {
	rest := l.source[l.at:]
	for i := prefix + 1; i < len(rest); i++ {
		switch rest[i] {
		case '\\':
			i++
		case '"':
			value := rest[prefix+1 : i]
			l.inspect(value)
			if strings.Contains(value, `\`) {
				// Nobody needs an escape in a path, so do not guess what it is.
				l.emitLiteral(other, `""`, i+1)
				return
			}
			l.emitLiteral(text, value, i+1)
			return
		}
	}
	l.complete = false
	l.advance(len(rest))
}

// character reads a character literal or a lifetime.
func (l *lexer) character() {
	rest := l.source[l.at+1:]
	if strings.HasPrefix(rest, `\`) && len(rest) > 2 {
		if end := strings.IndexByte(rest[2:], '\''); end >= 0 {
			l.emitLiteral(other, "''", end+4)
			return
		}
	}
	if _, size := utf8.DecodeRuneInString(rest); size > 0 && strings.HasPrefix(rest[size:], "'") {
		l.emitLiteral(other, "''", size+2)
		return
	}
	l.emit(other, "'", 1) // the name of the lifetime follows as a word
}
