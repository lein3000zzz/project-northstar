package check

import (
	"context"
	"errors"
	"fmt"
	"go/parser"
	"go/scanner"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/mod/modfile"

	"github.com/lein3000zzz/project-northstar/internal/manifest"
)

// goStandardLibrary lists the standard packages of the Go version that mod asks
// for. It works in an empty module, so the project's dependencies need not be
// downloaded and its settings do not matter.
func goStandardLibrary(ctx context.Context, mod *modfile.File) (std map[string]bool, err error) {
	dir, err := os.MkdirTemp("", "northstar-")
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	content := "module std.invalid\n"
	if mod.Go != nil {
		content += "go " + mod.Go.Version + "\n"
	}
	if mod.Toolchain != nil {
		content += "toolchain " + mod.Toolchain.Name + "\n"
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(content), 0o600); err != nil { // #nosec G703 -- our own temporary directory
		return nil, err
	}
	cmd := exec.CommandContext(ctx, "go", "list", "std")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOFLAGS=", "GO111MODULE=", "GOWORK=off", "GOOS=", "GOARCH=")
	out, err := cmd.Output()
	if err != nil {
		if exit, ok := errors.AsType[*exec.ExitError](err); ok {
			return nil, fmt.Errorf("go list std: %w: %s", err, exit.Stderr)
		}
		return nil, fmt.Errorf("go list std: %w", err)
	}
	// These two are not listed on every platform.
	std = map[string]bool{"C": true, "syscall/js": true}
	for pkg := range strings.FieldsSeq(string(out)) {
		std[pkg] = true
	}
	return std, nil
}

// goProject is what the source files of a project say about it. Everything is
// read directly: linters skip files with build tags, can be silenced with a
// comment, and do not look behind symlinks.
type goProject struct {
	manifest *manifest.Manifest
	module   string
	std      map[string]bool
	files    []goFile
	packages map[string]bool // directories that contain Go files
	entered  map[string]bool // layers whose directory was read
	ignored  []string        // directories go.mod tells Go to ignore
	// modules maps the path of every module this project uses to whether its
	// code is in this project too, outside every layer.
	modules map[string]bool
}

type goFile struct {
	path    string // slash-separated, relative to the project root
	imports []goImport
}

type goImport struct {
	path string
	line int
}

func checkGo(ctx context.Context, root string, m *manifest.Manifest) ([]Violation, error) {
	data, err := os.ReadFile(filepath.Join(root, "go.mod")) // #nosec G304 -- fixed name in the user's project
	if err != nil {
		return nil, err
	}
	mod, err := modfile.Parse("go.mod", data, nil)
	if err != nil {
		return nil, err
	}
	if mod.Module == nil {
		return nil, errors.New("go.mod does not declare a module")
	}
	std, err := goStandardLibrary(ctx, mod)
	if err != nil {
		return nil, err
	}
	p := goProject{
		manifest: m, module: mod.Module.Mod.Path, std: std,
		packages: map[string]bool{}, entered: map[string]bool{}, modules: map[string]bool{},
	}
	for _, ignore := range mod.Ignore {
		p.ignored = append(p.ignored, ignore.Path)
	}
	for _, require := range mod.Require {
		p.modules[require.Mod.Path] = false
	}
	if err := p.addReplacements(root, root, mod.Replace); err != nil {
		return nil, err
	}
	if err := p.addWorkspace(root); err != nil {
		return nil, err
	}
	violations, err := p.read(root)
	if err != nil {
		return nil, err
	}
	for _, name := range m.LayerNames() {
		dir := m.Layers[name].Path
		if problem, err := inspectDir(root, dir); err != nil {
			return nil, err
		} else if problem == "" && !p.entered[name] {
			violations = append(violations, Violation{
				Rule: RuleLayout, File: dir,
				Message: "layer " + name + " is inside another module or an ignored directory, which hides it from this check",
			})
		}
	}
	if len(p.files) == 0 && len(violations) == 0 {
		return nil, fmt.Errorf("there are no Go files in %s", root)
	}
	violations = append(violations, p.checkConfine(mod)...)
	for _, file := range p.files {
		violations = append(violations, p.checkFile(file)...)
	}
	return violations, nil
}

// addWorkspace takes the replacements from the go.work file that applies to
// root, if any. The modules it uses are found by read.
func (p *goProject) addWorkspace(root string) error {
	for dir := root; ; dir = filepath.Dir(dir) {
		name := filepath.Join(dir, "go.work")
		data, err := os.ReadFile(name) // #nosec G304 -- fixed name in or above the user's project
		if errors.Is(err, fs.ErrNotExist) {
			if dir == filepath.Dir(dir) {
				return nil
			}
			continue
		}
		if err != nil {
			return err
		}
		work, err := modfile.ParseWork(name, data, nil)
		if err != nil {
			return err
		}
		return p.addReplacements(root, dir, work.Replace)
	}
}

// addReplacements records modules that are replaced by a directory of this
// project. base is the directory that relative replacements start from.
func (p *goProject) addReplacements(root, base string, replacements []*modfile.Replace) error {
	for _, replace := range replacements {
		if replace.New.Version != "" {
			continue // another module, not a directory
		}
		dir := filepath.FromSlash(replace.New.Path)
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(base, dir)
		}
		dir, err := filepath.EvalSymlinks(dir)
		if errors.Is(err, fs.ErrNotExist) {
			continue // Go cannot use it either.
		}
		if err != nil {
			return err
		}
		if rel, err := filepath.Rel(root, dir); err == nil && filepath.IsLocal(rel) {
			p.modules[replace.Old.Path] = true
		}
	}
	return nil
}

// read collects the project's Go files, and reports whatever would keep code
// from being seen.
func (p *goProject) read(root string) ([]Violation, error) {
	var violations []Violation
	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(name string, entry fs.DirEntry, err error) error {
		rel, relErr := filepath.Rel(root, name)
		if relErr != nil {
			return relErr
		}
		file := filepath.ToSlash(rel)
		if file == "." {
			return err
		}
		layer := p.layerOf(file)
		if err != nil {
			if layer == "" && errors.Is(err, fs.ErrPermission) {
				return filepath.SkipDir // Go cannot build it either.
			}
			return err
		}
		if goIgnores(entry.Name()) || file == "vendor" {
			// Go still builds an ignored directory if it is imported by name,
			// which checkFile reports.
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.IsDir() && layer == "" && p.ignores(file) {
			return filepath.SkipDir
		}
		hidden := func(why string) {
			violations = append(violations, Violation{Rule: RuleLayout, File: file, Message: why})
		}
		switch {
		case entry.IsDir():
			data, err := os.ReadFile(filepath.Join(name, "go.mod")) // #nosec G304 G122 -- reading the user's project is the point
			switch {
			case errors.Is(err, fs.ErrNotExist):
			case layer == "" && errors.Is(err, fs.ErrPermission):
				return filepath.SkipDir
			case err != nil:
				return err
			case layer != "":
				hidden("a layer may not contain a module of its own")
			default:
				// A project of its own, as long as no layer imports it.
				if module := modfile.ModulePath(data); module != "" {
					p.modules[module] = true
				}
				return filepath.SkipDir
			}
			if layer != "" {
				p.entered[layer] = true
			}
			return nil
		case !entry.Type().IsRegular():
			if strings.HasSuffix(file, ".go") || (layer != "" && leadsToGo(name)) {
				hidden("a link hides the code behind it from this check")
			}
			return nil
		case !strings.HasSuffix(file, ".go"):
			return nil
		}

		p.packages[path.Dir(file)] = true
		source, err := os.ReadFile(name) // #nosec G304 G122 -- reading the user's project is the point
		if err != nil {
			return err
		}
		parsed, err := parser.ParseFile(fset, file, source, parser.ImportsOnly)
		if err != nil {
			violations = append(violations, syntaxViolation(file, err))
			return nil
		}
		found := goFile{path: file}
		for _, spec := range parsed.Imports {
			pkg, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return fmt.Errorf("%s: %w", file, err)
			}
			// Without adjusting for //line comments, which can claim anything.
			line := fset.PositionFor(spec.Pos(), false).Line
			found.imports = append(found.imports, goImport{path: pkg, line: line})
		}
		p.files = append(p.files, found)
		return nil
	})
	return violations, err
}

// ignores reports whether an ignore directive in go.mod covers a directory. A
// path that starts with "./" is relative to the root, any other matches at
// every depth.
func (p *goProject) ignores(dir string) bool {
	return slices.ContainsFunc(p.ignored, func(entry string) bool {
		if rooted, ok := strings.CutPrefix(entry, "./"); ok {
			return dir == rooted
		}
		return dir == entry || strings.HasSuffix(dir, "/"+entry)
	})
}

// leadsToGo reports whether a link points to a directory that contains Go
// files, or may lead to some through another link.
func leadsToGo(name string) bool {
	target, err := filepath.EvalSymlinks(name)
	if err != nil {
		return false // Go cannot follow it either.
	}
	info, err := os.Stat(target)
	if err != nil || !info.IsDir() {
		return false
	}
	err = filepath.WalkDir(target, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if strings.HasSuffix(name, ".go") || (!entry.IsDir() && !entry.Type().IsRegular()) {
			return fs.ErrExist
		}
		return nil
	})
	return err != nil
}

// goIgnores reports whether "./..." leaves out a file or directory by name.
func goIgnores(name string) bool {
	return strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") || name == "testdata"
}

func syntaxViolation(file string, err error) Violation {
	v := Violation{Rule: RuleSyntax, File: file, Message: err.Error()}
	if list, ok := errors.AsType[scanner.ErrorList](err); ok && len(list) > 0 {
		v.Line, v.Message = list[0].Pos.Line, list[0].Msg
	}
	return v
}

// checkConfine reports entries that cannot match anything, such as a
// misspelled standard package.
func (p *goProject) checkConfine(mod *modfile.File) []Violation {
	var violations []Violation
	for _, entry := range slices.Sorted(maps.Keys(p.manifest.Confine)) {
		pkg := strings.TrimSuffix(entry, manifest.Exact)
		first, _, _ := strings.Cut(pkg, "/")
		required := slices.ContainsFunc(mod.Require, func(r *modfile.Require) bool { return covers(r.Mod.Path, pkg) })
		if strings.Contains(first, ".") || p.std[pkg] || required {
			continue
		}
		violations = append(violations, Violation{
			Rule: RuleConfig, File: manifest.FileName, Message: fmt.Sprintf("confine: there is no package %s", pkg),
		})
	}
	return violations
}

func (p *goProject) checkFile(file goFile) []Violation {
	var violations []Violation
	from := p.layerOf(file.path)
	if from == "" {
		violations = append(violations, Violation{
			Rule: RuleLayout, File: file.path, Message: "this file is outside every layer in " + manifest.FileName,
		})
	}
	for _, imp := range file.imports {
		report := func(rule, format string, args ...any) {
			violations = append(violations, Violation{
				Rule: rule, File: file.path, Line: imp.line, Message: fmt.Sprintf(format, args...),
			})
		}
		for _, entry := range slices.Sorted(maps.Keys(p.manifest.Confine)) {
			dirs := p.manifest.Confine[entry]
			if covers(entry, imp.path) && !slices.ContainsFunc(dirs, func(dir string) bool { return within(dir, file.path) }) {
				report(RuleConfine, "%s may only be imported in %s", imp.path, strings.Join(dirs, ", "))
			}
		}
		if from == "" {
			continue // Reported above; there is no layer whose rules apply.
		}
		layer := p.manifest.Layers[from]
		target, inProject := strings.CutPrefix(imp.path, p.module+"/")
		switch {
		case imp.path == p.module:
			report(RuleImport, "layer %s may not import the project root, which is outside every layer", from)
		case inProject:
			p.checkProjectImport(from, file.path, target, report)
		case p.isLocalModule(imp.path):
			report(RuleImport, "layer %s may not import %s, a module in this project that is outside every layer", from, imp.path)
		case p.std[imp.path], slices.Contains(layer.External, manifest.Any),
			slices.ContainsFunc(layer.External, func(entry string) bool { return covers(entry, imp.path) }):
		default:
			report(RuleImport, "layer %s may not import %s", from, imp.path)
		}
	}
	return violations
}

// isLocalModule reports whether pkg comes from a module whose code is part of
// this project. Like Go, it lets the longest matching module path decide.
func (p *goProject) isLocalModule(pkg string) bool {
	best, local := "", false
	for module, isLocal := range p.modules {
		if covers(module, pkg) && len(module) > len(best) {
			best, local = module, isLocal
		}
	}
	return local
}

func (p *goProject) checkProjectImport(from, file, target string, report func(rule, format string, args ...any)) {
	layer := p.manifest.Layers[from]
	to := p.layerOf(target)
	switch {
	case slices.ContainsFunc(strings.Split(target, "/"), goIgnores):
		report(RuleLayout, "%s is in a directory that Go tools ignore, which hides it from this check", target)
		return
	case to == "":
		report(RuleImport, "layer %s may not import %s, which is outside every layer", from, target)
		return
	case !p.packages[target]:
		// Another module can claim this path and supply the code.
		report(RuleLayout, "%s has no Go files in this project", target)
		return
	case to != from && !slices.Contains(layer.MayImport, to) && !slices.Contains(layer.MayImport, manifest.Any):
		report(RuleImport, "layer %s may not import %s (layer %s)", from, target, to)
		return
	}
	if to != from || !layer.Isolate {
		return
	}
	fromPart, toPart := part(layer.Path, path.Dir(file)), part(layer.Path, target)
	switch {
	case toPart == "" || fromPart == toPart:
	case fromPart == "":
		// Otherwise the parts could reach each other through the shared root.
		report(RuleIsolate, "the root of layer %s may not import its part %s", from, toPart)
	default:
		report(RuleIsolate, "%s and %s are separate parts of layer %s and may not import each other", fromPart, toPart, from)
	}
}

// layerOf returns the layer that a file or directory belongs to, or "".
func (p *goProject) layerOf(name string) string {
	for layer, spec := range p.manifest.Layers {
		if name == spec.Path || within(spec.Path, name) {
			return layer
		}
	}
	return ""
}

// covers reports whether entry names pkg or a package above it. An entry that
// ends in "$" names only itself.
func covers(entry, pkg string) bool {
	if exact, ok := strings.CutSuffix(entry, manifest.Exact); ok {
		return pkg == exact
	}
	return pkg == entry || within(entry, pkg)
}

// within reports whether the slash-separated path is below dir.
func within(dir, path string) bool {
	return strings.HasPrefix(path, dir+"/")
}

// part returns the direct subdirectory of layer that dir belongs to, or "".
func part(layer, dir string) string {
	rest, ok := strings.CutPrefix(dir, layer+"/")
	if !ok {
		return ""
	}
	first, _, _ := strings.Cut(rest, "/")
	return first
}
