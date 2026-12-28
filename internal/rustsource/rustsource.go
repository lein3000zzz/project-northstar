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
	// Complete is false if the source ends inside a string or comment, which
	// means that something may be missing.
	Complete bool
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
	for i := range r.tokens {
		r.at(i)
	}
	r.found.Complete = l.complete
	return r.found
}

type reader struct {
	tokens []token
	found  Source
}

func (r *reader) get(i int) token {
	if i < 0 || i >= len(r.tokens) {
		return token{kind: other}
	}
	return r.tokens[i]
}

func (r *reader) at(i int) {
	t := r.tokens[i]
	switch {
	case t.is("std"):
		// "a::std" and "a.std" are something else, "::std" and "$crate" are not.
		before := r.get(i - 1)
		if before.is(".") || (before.is("::") && r.get(i-2).kind == word && !isKeyword(r.get(i-2).value)) {
			return
		}
		// A variable can have this name too, for a standard deviation.
		if next := r.get(i + 1); next.is("::") || next.is("as") || (before.is("crate") && r.get(i-2).is("extern")) {
			r.path(i, nil)
		}
	case t.is("include"):
		if r.get(i + 1).is("!") {
			r.include(i)
		} else if r.get(i-1).is("::") || r.inTree(i) {
			// Imported, perhaps under another name.
			r.found.Inclusions = append(r.found.Inclusions, Inclusion{Line: t.line})
		}
	case t.is("path") && r.get(i+1).is("=") && r.isModulePath(i):
		inclusion := Inclusion{Line: t.line}
		if file := r.get(i + 2); file.kind == text {
			inclusion.File = file.value
		}
		r.found.Inclusions = append(r.found.Inclusions, inclusion)
	}
}

func isKeyword(name string) bool {
	return slices.Contains([]string{"use", "in", "return", "as", "dyn", "impl", "mut", "else", "match", "pub", "where", "for"}, name)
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
			add()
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

// inTree reports whether tokens[i] is inside the braces of a use declaration.
func (r *reader) inTree(i int) bool {
	for j := i - 1; j >= 0; j-- {
		switch t := r.tokens[j]; {
		case t.is("use"):
			return true
		case t.is(";"), t.is("("), t.is(")"), t.is("!"), t.is("="), t.is("."):
			return false
		}
	}
	return false
}

// include reads include!(...), starting at tokens[i].
func (r *reader) include(i int) {
	inclusion := Inclusion{Line: r.tokens[i].line}
	argument := i + 3 // after "!" and the bracket
	switch {
	case r.get(argument).kind == text:
		inclusion.File = r.get(argument).value
	case r.get(argument).is("concat") && r.get(argument+3).is("env") && r.get(argument+6).value == "OUT_DIR" &&
		r.get(argument+8).is(",") && r.get(argument+9).kind == text && !strings.Contains(r.get(argument+9).value, "..") &&
		(r.get(argument+10).is(")") || r.get(argument+11).is(")")):
		// include!(concat!(env!("OUT_DIR"), "/file.rs"))
		inclusion.Generated = true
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
	complete bool
}

func (l *lexer) run() {
	for l.at < len(l.source) {
		rest := l.source[l.at:]
		r, size := utf8.DecodeRuneInString(rest)
		switch {
		case unicode.IsSpace(r) || r == '\uFEFF':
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

func isStart(r rune) bool { return r == '_' || unicode.IsLetter(r) }
func isPart(r rune) bool  { return isStart(r) || unicode.IsDigit(r) || unicode.Is(unicode.Mn, r) }

func (l *lexer) emit(k kind, value string, size int) {
	l.tokens = append(l.tokens, token{kind: k, value: value, line: l.line})
	l.advance(size)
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
		l.emit(text, rest[start:start+closing], start+closing+1+hashes)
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

// quoted reads a string whose quote is prefix bytes ahead.
func (l *lexer) quoted(prefix int) {
	rest := l.source[l.at:]
	for i := prefix + 1; i < len(rest); i++ {
		switch rest[i] {
		case '\\':
			i++
		case '"':
			value := rest[prefix+1 : i]
			if strings.Contains(value, `\`) {
				// Nobody needs an escape in a path, so do not guess what it is.
				l.emit(other, `""`, i+1)
				return
			}
			l.emit(text, value, i+1)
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
			l.emit(other, "''", end+4)
			return
		}
	}
	if _, size := utf8.DecodeRuneInString(rest); size > 0 && strings.HasPrefix(rest[size:], "'") {
		l.emit(other, "''", size+2)
		return
	}
	l.emit(other, "'", 1) // the name of the lifetime follows as a word
}
