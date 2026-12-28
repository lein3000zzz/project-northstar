// Package bundle reads template bundles: the catalogue of what can be
// generated, and the template files themselves.
//
// Bundles are data. Templates can only read the values in Data; they cannot
// run commands, read files, or choose where output goes outside the project.
package bundle

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"text/template"
	"text/template/parse"
	"unicode"

	"go.yaml.in/yaml/v3"

	"github.com/lein3000zzz/project-northstar/internal/manifest"
)

const (
	// Schema is the bundle format this build understands.
	Schema = 2

	catalogFile = "bundle.yaml"
	sharedDir   = "_shared"
	suffix      = ".tmpl"
	namePart    = "__name__"

	// Generated files are small. The limits stop a broken or hostile template
	// from filling memory.
	maxFileBytes  = 1 << 20
	maxTotalBytes = 16 << 20
	maxFiles      = 1000
	maxPathLength = 200
)

var (
	bundleVersion = regexp.MustCompile(`^\d+\.\d+\.\d+$`)
	catalogName   = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	pathElement   = regexp.MustCompile(`^[A-Za-z0-9._-]*[A-Za-z0-9_-]$`)
)

// Catalog describes what a bundle can generate.
type Catalog struct {
	Schema    int                 `yaml:"schema"`
	Version   string              `yaml:"version"`
	Languages map[string]Language `yaml:"languages"`
}

// Language is a supported language with its architectures and options.
type Language struct {
	Title         string            `yaml:"title"`
	Architectures map[string]string `yaml:"architectures"`
	Options       map[string]Option `yaml:"options"`
}

// Option is a choice specific to one language, such as its HTTP library.
type Option struct {
	Title   string   `yaml:"title"`
	Default string   `yaml:"default"`
	Values  []string `yaml:"values"`
}

// Data is everything a template can read.
type Data struct {
	Name         string
	Module       string
	Architecture string
	Guard        string
	Options      map[string]string
	Example      bool
	Docker       bool
	// Templates is the bundle version, recorded in the manifest.
	Templates string
	// Northstar is the version of this tool that the project should run.
	Northstar string
}

// Bundle is an opened template bundle.
type Bundle struct {
	Catalog Catalog
	files   fs.FS
}

// Open reads and validates the bundle rooted at files.
func Open(files fs.FS) (*Bundle, error) {
	raw, err := readFile(files, catalogFile)
	if err != nil {
		return nil, fmt.Errorf("open template bundle: %w", err)
	}
	// The schema is read first so a newer format reports its version, not
	// whichever field happens to be new.
	var head struct {
		Schema int `yaml:"schema"`
	}
	if err := yaml.Unmarshal(raw, &head); err != nil {
		return nil, fmt.Errorf("parse %s: %w", catalogFile, err)
	}
	if head.Schema != Schema {
		return nil, fmt.Errorf("template bundle uses schema %d, this version understands schema %d", head.Schema, Schema)
	}
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	b := &Bundle{files: files}
	if err := dec.Decode(&b.Catalog); err != nil {
		return nil, fmt.Errorf("parse %s: %w", catalogFile, err)
	}
	// A newer tool may check languages that this one cannot. Leaving them out
	// keeps the rest of the bundle usable.
	maps.DeleteFunc(b.Catalog.Languages, func(name string, _ Language) bool {
		return !slices.Contains(manifest.Languages(), name)
	})
	if err := b.Catalog.validate(); err != nil {
		return nil, fmt.Errorf("invalid %s: %w", catalogFile, err)
	}
	return b, nil
}

func (c Catalog) validate() error {
	if !bundleVersion.MatchString(c.Version) {
		return fmt.Errorf("version %q is not of the form 1.2.3", c.Version)
	}
	if len(c.Languages) == 0 {
		return errors.New("no languages")
	}
	for name, lang := range c.Languages {
		if err := checkNames(name, lang); err != nil {
			return err
		}
		if len(lang.Architectures) == 0 {
			return fmt.Errorf("language %s has no architectures", name)
		}
		for option, spec := range lang.Options {
			if !slices.Contains(spec.Values, spec.Default) {
				return fmt.Errorf("language %s: the default of option %s is not one of its values", name, option)
			}
		}
	}
	return nil
}

// checkNames keeps text that ends up in a terminal free of surprises.
func checkNames(name string, lang Language) error {
	names := []string{name}
	texts := []string{lang.Title}
	for architecture, summary := range lang.Architectures {
		names, texts = append(names, architecture), append(texts, summary)
	}
	for option, spec := range lang.Options {
		names, texts = append(append(names, option), spec.Values...), append(texts, spec.Title)
	}
	for _, n := range names {
		if !catalogName.MatchString(n) {
			return fmt.Errorf("%q is not a valid name", n)
		}
	}
	for _, text := range texts {
		if strings.ContainsFunc(text, func(r rune) bool { return !unicode.IsPrint(r) }) {
			return fmt.Errorf("%q contains characters that cannot be printed", text)
		}
	}
	return nil
}

// Language looks up a language by name.
func (c Catalog) Language(name string) (Language, error) {
	lang, ok := c.Languages[name]
	if !ok {
		return Language{}, unknown("language", name, slices.Sorted(maps.Keys(c.Languages)))
	}
	return lang, nil
}

// CheckArchitecture reports whether the language offers the architecture.
func (l Language) CheckArchitecture(name string) error {
	if _, ok := l.Architectures[name]; !ok {
		return unknown("architecture", name, slices.Sorted(maps.Keys(l.Architectures)))
	}
	return nil
}

// ResolveOptions fills in defaults and rejects options or values the language
// does not have.
func (l Language) ResolveOptions(chosen map[string]string) (map[string]string, error) {
	resolved := map[string]string{}
	for name, spec := range l.Options {
		resolved[name] = spec.Default
	}
	for _, name := range slices.Sorted(maps.Keys(chosen)) {
		spec, ok := l.Options[name]
		if !ok {
			return nil, fmt.Errorf("--%s is not available for %s", name, l.Title)
		}
		if !slices.Contains(spec.Values, chosen[name]) {
			return nil, unknown("--"+name+" value", chosen[name], spec.Values)
		}
		resolved[name] = chosen[name]
	}
	return resolved, nil
}

func unknown(kind, got string, known []string) error {
	return fmt.Errorf("unknown %s %q, choose one of: %s", kind, got, strings.Join(known, ", "))
}

// Render renders the shared templates for language and those for data's
// architecture, which win when both define a file. Templates that render to
// nothing but whitespace are left out, which is how a template opts out.
func (b *Bundle) Render(language string, data Data) (map[string][]byte, error) {
	out := map[string][]byte{}
	total, count := 0, 0
	for _, layer := range []string{sharedDir, data.Architecture} {
		root := path.Join(language, layer)
		err := fs.WalkDir(b.files, root, func(file string, entry fs.DirEntry, err error) error {
			if err != nil {
				if layer == sharedDir && errors.Is(err, fs.ErrNotExist) {
					return nil
				}
				return err
			}
			if entry.IsDir() {
				return nil
			}
			if count++; count > maxFiles {
				return fmt.Errorf("more than %d templates", maxFiles)
			}
			if !entry.Type().IsRegular() {
				return fmt.Errorf("%s: not a regular file", file)
			}
			target, content, read, err := b.renderFile(root, file, data)
			if err != nil {
				return err
			}
			if total += read + len(content); total > maxTotalBytes {
				return fmt.Errorf("templates take or produce more than %d bytes", maxTotalBytes)
			}
			delete(out, target)
			// Conditionals leave uneven blank lines at the end of a file.
			if content = bytes.TrimRight(content, " \t\r\n"); len(content) > 0 {
				out[target] = append(content, '\n')
			}
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("render templates: %w", err)
		}
	}
	return out, nil
}

func (b *Bundle) renderFile(root, file string, data Data) (target string, content []byte, read int, err error) {
	target, ok := strings.CutSuffix(strings.TrimPrefix(file, root+"/"), suffix)
	if !ok {
		return "", nil, 0, fmt.Errorf("%s: template files must end in %s", file, suffix)
	}
	target = strings.ReplaceAll(target, namePart, data.Name)
	if err := checkOutputPath(target); err != nil {
		return "", nil, 0, fmt.Errorf("%s: %w", file, err)
	}
	raw, err := readFile(b.files, file)
	if err != nil {
		return "", nil, 0, err
	}
	tmpl, err := template.New(file).Delims("[[", "]]").Option("missingkey=error").Funcs(withoutText).Parse(string(raw))
	if err != nil {
		return "", nil, 0, err
	}
	if len(tmpl.Templates()) > 1 {
		return "", nil, 0, fmt.Errorf("%s: templates may not define others", file)
	}
	if tmpl.Tree != nil {
		if err := checkNodes(tmpl.Root); err != nil {
			return "", nil, 0, fmt.Errorf("%s: %w", file, err)
		}
	}
	var buf bytes.Buffer
	if err := tmpl.Execute(&limitedWriter{buf: &buf, left: maxFileBytes}, data); err != nil {
		return "", nil, 0, err
	}
	return target, buf.Bytes(), len(raw), nil
}

// withoutText disables the functions that build text, which could be used to
// double a value until memory runs out.
var withoutText = func() template.FuncMap {
	funcs := template.FuncMap{}
	for _, name := range []string{"html", "js", "print", "printf", "println", "urlquery"} {
		funcs[name] = func(...any) (string, error) { return "", fmt.Errorf("%s is not available in templates", name) }
	}
	return funcs
}()

var errOnlyValues = errors.New("templates may only use values and conditions")

// checkPipe rejects variables, which make rendering slower the more there are.
func checkPipe(pipe *parse.PipeNode) error {
	if pipe != nil && len(pipe.Decl) > 0 {
		return errOnlyValues
	}
	return nil
}

// checkNodes allows only text, values, and conditions. Without loops and
// calls to other templates, rendering takes time in proportion to the
// template's size.
func checkNodes(node parse.Node) error {
	switch n := node.(type) {
	case nil, *parse.TextNode, *parse.CommentNode:
		return nil
	case *parse.ActionNode:
		return checkPipe(n.Pipe)
	case *parse.ListNode:
		if n == nil {
			return nil
		}
		for _, child := range n.Nodes {
			if err := checkNodes(child); err != nil {
				return err
			}
		}
		return nil
	case *parse.IfNode:
		return errors.Join(checkPipe(n.Pipe), checkNodes(n.List), checkNodes(n.ElseList))
	default:
		return errOnlyValues
	}
}

// readFile reads a file of limited size. Archives can claim one size and
// deliver another.
func readFile(files fs.FS, name string) (data []byte, err error) {
	f, err := files.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	data, err = io.ReadAll(io.LimitReader(f, maxFileBytes+1))
	if err == nil && len(data) > maxFileBytes {
		err = fmt.Errorf("%s is larger than %d bytes", name, maxFileBytes)
	}
	return data, err
}

// checkOutputPath accepts paths that mean the same plain file on every
// platform. Git runs commands named in a repository's configuration, so nothing
// may look like one: not .git, and not a file named HEAD, which every bare
// repository has.
func checkOutputPath(target string) error {
	if !fs.ValidPath(target) || !filepath.IsLocal(filepath.FromSlash(target)) {
		return fmt.Errorf("output path %q is not inside the project", target)
	}
	if len(target) > maxPathLength {
		return fmt.Errorf("output path %.50q... is too long", target)
	}
	if strings.EqualFold(path.Base(target), "HEAD") {
		return fmt.Errorf("output path %q is not allowed", target)
	}
	for element := range strings.SplitSeq(target, "/") {
		if !pathElement.MatchString(element) || strings.EqualFold(element, ".git") {
			return fmt.Errorf("output path %q is not allowed", target)
		}
	}
	return nil
}

// limitedWriter fails once more than left bytes are written.
type limitedWriter struct {
	buf  *bytes.Buffer
	left int
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	if len(p) > w.left {
		return 0, fmt.Errorf("output is larger than %d bytes", maxFileBytes)
	}
	w.left -= len(p)
	return w.buf.Write(p)
}

// CheckClashes reports files that cannot exist side by side on every platform:
// names that differ only in case, and a file where another needs a directory.
func CheckClashes(files map[string][]byte) error {
	names := map[string]string{}
	for _, file := range slices.Sorted(maps.Keys(files)) {
		if other, clash := names[strings.ToLower(file)]; clash {
			return fmt.Errorf("%s and %s differ only in case", other, file)
		}
		names[strings.ToLower(file)] = file
	}
	for file := range files {
		for dir := path.Dir(strings.ToLower(file)); dir != "."; dir = path.Dir(dir) {
			if other, clash := names[dir]; clash {
				return fmt.Errorf("%s is a file, but %s needs a directory there", other, file)
			}
		}
	}
	return nil
}
