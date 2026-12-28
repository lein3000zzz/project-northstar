// Package tsimport finds the imports in TypeScript and JavaScript source,
// including those that only concern types, which compilers drop.
//
// It splits the source into tokens but does not parse it, so a caller that must
// not miss an import should compare the result with that of a parser. That also
// finds imports whose path is a variable, which look like methods of that name.
package tsimport

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Import is one place where a file imports another.
type Import struct {
	// Path is what is imported, or empty if it is computed when the code runs.
	Path string
	Line int
}

type kind int

const (
	word kind = iota
	text      // a string, or a template without substitutions
	other
)

type token struct {
	kind  kind
	value string
	line  int
}

func (t token) is(value string) bool { return t.kind != text && t.value == value }

// Find returns the imports in source, in order. It reports false if the source
// ends inside a template or comment, which means that some may be missing.
func Find(source string) (imports []Import, complete bool) {
	l := lexer{source: source, line: 1}
	l.run()
	imports = l.references
	tokens := l.tokens
	get := func(i int) token {
		if i < 0 || i >= len(tokens) {
			return token{kind: other}
		}
		return tokens[i]
	}
	call := func(i int) { // tokens[i] is followed by "("
		argument, end := get(i+2), get(i+3)
		switch {
		case argument.kind == text && (end.is(")") || end.is(",")):
			imports = append(imports, Import{Path: argument.value, Line: tokens[i].line})
		case argument.kind == text, argument.is("`"):
			imports = append(imports, Import{Line: tokens[i].line})
		}
	}
	for i, t := range tokens {
		if t.kind != word || (get(i-1).is(".") && !get(i-2).is(".")) {
			continue // a property; "...import()" is not
		}
		next := get(i + 1)
		switch t.value {
		case "require":
			indirect := next.is(".") && slices.Contains([]string{"apply", "bind", "call"}, get(i+2).value)
			switch {
			case next.is("("):
				call(i)
			case indirect, next.is("?") && get(i+2).is("."):
				imports = append(imports, Import{Line: t.line})
			}
		case "import":
			switch {
			case next.is("("):
				call(i)
			case next.kind == text:
				imports = append(imports, Import{Path: next.value, Line: next.line})
			case !next.is(".") && !next.is(":"):
				if from, ok := findFrom(tokens[i+1:]); ok {
					imports = append(imports, from)
				}
			}
		case "export":
			if next.is("type") {
				next = get(i + 2)
			}
			if next.is("{") || next.is("*") {
				if from, ok := findFrom(tokens[i+1:]); ok {
					imports = append(imports, from)
				}
			}
		}
	}
	slices.SortStableFunc(imports, func(a, b Import) int { return a.Line - b.Line })
	return imports, !l.cut
}

// findFrom looks for `from "path"` before the statement can have ended.
func findFrom(tokens []token) (Import, bool) {
	inBraces := false
	for i, t := range tokens {
		switch {
		case t.is("{"):
			inBraces = true
		case t.is("}"):
			inBraces = false
			if i+1 >= len(tokens) || !tokens[i+1].is("from") {
				return Import{}, false
			}
		case inBraces:
		case t.is("from") && i+1 < len(tokens) && tokens[i+1].kind == text:
			return Import{Path: tokens[i+1].value, Line: tokens[i+1].line}, true
		case t.kind == text, t.is(";"), t.is("="), t.is("("), t.is("import"), t.is("export"):
			return Import{}, false
		}
	}
	return Import{}, false
}

type lexer struct {
	source     string
	at, line   int
	tokens     []token
	references []Import
	// braces holds, for each open template substitution, how many braces are
	// open inside it.
	braces []int
	// conditions holds, for each open parenthesis, whether it belongs to a
	// statement such as if. A regular expression can follow those.
	conditions     []bool
	afterCondition bool
	cut            bool // the source ended too early
}

// reference matches a triple-slash directive that pulls in other files.
var reference = regexp.MustCompile(`^///\s*<reference\s(?:[^>]*\s)?(path|types)\s*=\s*(?:"([^"]*)"|'([^']*)')`)

func (l *lexer) run() {
	if strings.HasPrefix(l.source, "#!") {
		l.skipLine()
	}
	for l.at < len(l.source) {
		rest := l.source[l.at:]
		c := rest[0]
		switch {
		case c == '\n':
			l.line++
			l.at++
		case strings.HasPrefix(rest, "//"):
			if m := reference.FindStringSubmatch(rest); m != nil {
				path := m[2] + m[3]
				if m[1] == "path" && !strings.HasPrefix(path, ".") && !strings.HasPrefix(path, "/") {
					path = "./" + path
				}
				l.references = append(l.references, Import{Path: path, Line: l.line})
			}
			l.skipLine()
		case strings.HasPrefix(rest, "/*"):
			end := strings.Index(rest[2:], "*/")
			if end < 0 {
				end = len(rest) - 4
				l.cut = true
			}
			l.advance(end + 4)
		case c == '"' || c == '\'':
			l.quoted(c)
		case c == '`':
			l.at++
			l.template(true)
		case c == '/' && l.regexCanStart():
			l.regex()
		case c == '{':
			if n := len(l.braces); n > 0 {
				l.braces[n-1]++
			}
			l.emit(other, "{", 1)
		case c == '}':
			if n := len(l.braces); n > 0 {
				if l.braces[n-1] == 0 {
					l.braces = l.braces[:n-1]
					l.at++
					l.template(false)
					continue
				}
				l.braces[n-1]--
			}
			l.emit(other, "}", 1)
		default:
			r, size := utf8.DecodeRuneInString(rest)
			switch {
			case unicode.IsSpace(r) || r == '\uFEFF':
				l.at += size
			case isWord(r):
				end := strings.IndexFunc(rest, func(r rune) bool { return !isWord(r) })
				if end < 0 {
					end = len(rest)
				}
				l.emit(word, rest[:end], end)
			default:
				l.emit(other, rest[:size], size)
			}
		}
	}
}

func isWord(r rune) bool {
	return r == '_' || r == '$' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

func (l *lexer) emit(k kind, value string, size int) {
	l.afterCondition = false
	if k == other && value == "(" {
		n := len(l.tokens)
		l.conditions = append(l.conditions, n > 0 && l.tokens[n-1].kind == word &&
			slices.Contains([]string{"if", "while", "for", "with"}, l.tokens[n-1].value))
	}
	if n := len(l.conditions); k == other && value == ")" && size == 1 && n > 0 {
		l.afterCondition = l.conditions[n-1]
		l.conditions = l.conditions[:n-1]
	}
	l.tokens = append(l.tokens, token{kind: k, value: value, line: l.line})
	l.advance(size)
}

func (l *lexer) advance(size int) {
	end := min(l.at+size, len(l.source))
	l.line += strings.Count(l.source[l.at:end], "\n")
	l.at = end
}

func (l *lexer) skipLine() {
	if end := strings.IndexAny(l.source[l.at:], "\r\n\u2028\u2029"); end >= 0 {
		l.at += end
	} else {
		l.at = len(l.source)
	}
}

// quoted reads a string. One that does not end on its line is not a string, but
// text in JSX or part of a regular expression, so only the quote is skipped.
func (l *lexer) quoted(quote byte) {
	for i := l.at + 1; i < len(l.source); i++ {
		switch l.source[i] {
		case '\\':
			if strings.HasPrefix(l.source[i+1:], "\r\n") {
				i++
			}
			i++
		case '\n':
			l.at++
			return
		case quote:
			l.emit(text, unescape(l.source[l.at+1:i]), i+1-l.at)
			return
		}
	}
	l.at++
}

// template reads a template up to its end or its next substitution.
func (l *lexer) template(first bool) {
	for i := l.at; i < len(l.source); i++ {
		switch {
		case l.source[i] == '\\':
			i++
		case l.source[i] == '`':
			if first {
				l.emit(text, unescape(l.source[l.at:i]), i+1-l.at)
			} else {
				l.emit(other, "`", i+1-l.at)
			}
			return
		case strings.HasPrefix(l.source[i:], "${"):
			l.emit(other, "`", i+2-l.at)
			l.braces = append(l.braces, 0)
			return
		}
	}
	l.at = len(l.source)
	l.cut = true
}

// beforeRegex lists words after which a value, not an operator, follows.
var beforeRegex = strings.Fields("await case delete do else in instanceof new of return throw typeof void yield")

func (l *lexer) regexCanStart() bool {
	if len(l.tokens) == 0 {
		return true
	}
	last := l.tokens[len(l.tokens)-1]
	switch last.kind {
	case word:
		return slices.Contains(beforeRegex, last.value)
	case text:
		return false
	default:
		if last.value == ")" {
			return l.afterCondition
		}
		// "}" usually ends a block, and "</" is a closing tag in JSX.
		return !slices.Contains([]string{"]", "`", "<"}, last.value)
	}
}

func (l *lexer) regex() {
	inClass := false
	for i := l.at + 1; i < len(l.source); i++ {
		switch c := l.source[i]; {
		case c == '\\':
			i++
		case c == '\n':
			l.emit(other, "/", 1) // not a regular expression after all
			return
		case c == '[':
			inClass = true
		case c == ']':
			inClass = false
		case c == '/' && !inClass:
			l.emit(other, ")", i+1-l.at) // like any finished value
			return
		}
	}
	l.emit(other, "/", 1)
}

var escape = regexp.MustCompile(`(?s)\\(u\{[0-9A-Fa-f]+\}|u[0-9A-Fa-f]{4}|x[0-9A-Fa-f]{2}|\r\n|.)`)

func unescape(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	return escape.ReplaceAllStringFunc(s, func(e string) string {
		e = e[1:]
		if len(e) > 1 && (e[0] == 'u' || e[0] == 'x') {
			code, err := strconv.ParseUint(strings.Trim(e[1:], "{}"), 16, 32)
			if err != nil || code > unicode.MaxRune {
				return ""
			}
			return string(rune(code))
		}
		switch e {
		case "n":
			return "\n"
		case "r":
			return "\r"
		case "t":
			return "\t"
		case "\n", "\r\n":
			return ""
		}
		return e
	})
}
