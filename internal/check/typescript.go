package check

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/evanw/esbuild/pkg/api"

	"github.com/lein3000zzz/project-northstar/internal/manifest"
	"github.com/lein3000zzz/project-northstar/internal/node"
	"github.com/lein3000zzz/project-northstar/internal/tsimport"
)

const packageFile = "package.json"

var codeExtensions = []string{".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs"}

func isTypeScript(file string) bool {
	return slices.Contains(codeExtensions, strings.ToLower(path.Ext(file)))
}

// dataExtensions lists files that Node.js does not run as JavaScript. It runs
// any other file that is required, whatever its extension.
var dataExtensions = []string{".json", ".node", ".wasm"}

// tsProject is what the source files of a TypeScript project say about it.
type tsProject struct {
	rules
	root  string
	files []tsFile
	// local maps the names of packages whose code is in this project to their
	// directory.
	local map[string]string
	// aliases maps names that packages are installed under to their real names.
	aliases map[string]string
	// dependencies are the packages that package.json asks for, and installed
	// also has those that came with them.
	dependencies, installed map[string]bool
	// name is the project's own, and defined holds the "imports" and "exports"
	// of its package.json. Which target of an entry is used depends on who asks,
	// so they are all kept.
	name    string
	defined map[string][]string
	scanned map[string]*tsFile
}

type tsFile struct {
	path    string // slash-separated, relative to the project root
	imports []tsimport.Import
}

type packageJSON struct {
	name             string
	dependencies     map[string]string
	imports, exports any
}

func readPackage(name string) (p packageJSON, err error) {
	fields, err := readJSON(name)
	if err != nil {
		return p, err
	}
	p.name, _ = fields["name"].(string)
	p.imports, p.exports = fields["imports"], fields["exports"]
	p.dependencies = map[string]string{}
	for _, group := range []string{"dependencies", "devDependencies", "peerDependencies", "optionalDependencies"} {
		versions, _ := fields[group].(map[string]any)
		for dependency, version := range versions {
			p.dependencies[dependency], _ = version.(string)
		}
	}
	return p, nil
}

// readJSON reads an object. Unlike a struct, a map does not confuse keys that
// differ only in case.
func readJSON(name string) (map[string]any, error) {
	data, err := os.ReadFile(name) // #nosec G304 -- fixed names in the user's project
	if err != nil {
		return nil, err
	}
	var fields map[string]any
	if err := json.Unmarshal(bytes.TrimPrefix(data, []byte("\uFEFF")), &fields); err != nil {
		return nil, fmt.Errorf("parse %s: %w", name, err)
	}
	return fields, nil
}

func checkTypeScript(root string, m *manifest.Manifest) ([]Violation, error) {
	pkg, err := readPackage(filepath.Join(root, packageFile))
	if err != nil {
		return nil, err
	}
	p := tsProject{
		rules: rules{m}, root: root, local: map[string]string{}, aliases: map[string]string{},
		dependencies: map[string]bool{}, installed: map[string]bool{},
		name: pkg.name, defined: map[string][]string{}, scanned: map[string]*tsFile{},
	}
	if err := p.readLock(); err != nil {
		return nil, err
	}
	for name, version := range pkg.dependencies {
		p.addDependency(name, version)
	}
	p.define(pkg)
	violations, err := p.read()
	if err != nil {
		return nil, err
	}
	if len(p.files) == 0 && len(violations) == 0 {
		return nil, fmt.Errorf("there are no TypeScript files in %s", root)
	}
	for i := range p.files {
		p.scanned[p.files[i].path] = &p.files[i]
	}
	// With "{}", files below the root cannot bring settings of their own.
	byNode, broken, err := p.resolve("", "{}")
	if err != nil {
		return nil, err
	}
	byTypes := byNode
	if _, err := os.Stat(filepath.Join(root, "tsconfig.json")); err == nil {
		if byTypes, broken, err = p.resolve("tsconfig.json", ""); err != nil {
			return nil, err
		}
	}
	violations = append(violations, broken...)
	violations = append(violations, p.checkConfine()...)
	for _, file := range p.files {
		violations = append(violations, p.checkFile(file, byNode, byTypes)...)
	}
	return violations, nil
}

// allTargets returns every path in a value of "imports", whatever its condition.
func allTargets(value any) []string {
	var targets []string
	switch v := value.(type) {
	case string:
		targets = append(targets, v)
	case []any:
		for _, item := range v {
			targets = append(targets, allTargets(item)...)
		}
	case map[string]any:
		for _, condition := range slices.Sorted(maps.Keys(v)) {
			targets = append(targets, allTargets(v[condition])...)
		}
	}
	return targets
}

// define reads the names that package.json gives to files of this project.
func (p *tsProject) define(pkg packageJSON) {
	imports, _ := pkg.imports.(map[string]any)
	for name, value := range imports {
		p.defined[name] = allTargets(value)
	}
	if pkg.exports == nil {
		return // then the project cannot import itself by name
	}
	exports, _ := pkg.exports.(map[string]any)
	subpaths := false
	for name, value := range exports {
		if strings.HasPrefix(name, ".") {
			p.defined[p.name+name[1:]] = allTargets(value)
			subpaths = true
		}
	}
	if !subpaths {
		p.defined[p.name] = allTargets(pkg.exports)
	}
	p.local[p.name] = "."
}

// isDefined reports whether only package.json can say what a specifier means.
func (p *tsProject) isDefined(specifier string) bool {
	return strings.HasPrefix(specifier, "#") || p.local[node.PackageOf(specifier)] == "."
}

// targetsOf returns the targets of the entry that Node.js picks for a
// specifier: the exact one, or the most specific pattern.
func (p *tsProject) targetsOf(specifier string) []origin {
	targets, middle, best := p.defined[specifier], "", ""
	if targets == nil {
		for _, pattern := range slices.Sorted(maps.Keys(p.defined)) {
			before, after, ok := strings.Cut(pattern, "*")
			if !ok || len(specifier) < len(before)+len(after) ||
				!strings.HasPrefix(specifier, before) || !strings.HasSuffix(specifier, after) {
				continue
			}
			bestBefore, _, _ := strings.Cut(best, "*")
			if best == "" || len(before) > len(bestBefore) || (len(before) == len(bestBefore) && len(pattern) > len(best)) {
				targets, best = p.defined[pattern], pattern
				middle = specifier[len(before) : len(specifier)-len(after)]
			}
		}
	}
	var origins []origin
	for _, target := range targets {
		origins = append(origins, origin{".", strings.ReplaceAll(target, "*", middle)})
	}
	return origins
}

// readLock learns from package-lock.json, if there is one, which packages get
// installed, and under which names.
func (p *tsProject) readLock() error {
	lock, err := readJSON(filepath.Join(p.root, "package-lock.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	packages, _ := lock["packages"].(map[string]any)
	for dir, entry := range packages {
		name, ok := strings.CutPrefix(dir, "node_modules/")
		if !ok || strings.Contains(name, "/node_modules/") {
			continue
		}
		p.installed[name] = true
		fields, _ := entry.(map[string]any)
		if original, _ := fields["name"].(string); original != "" && original != name {
			p.aliases[name] = original
		}
	}
	return nil
}

func (p *tsProject) addDependency(name, version string) {
	p.dependencies[name], p.installed[name] = true, true
	if target, ok := strings.CutPrefix(version, "npm:"); ok {
		if i := strings.LastIndex(target, "@"); i > 0 {
			target = target[:i]
		}
		p.aliases[name] = target
		p.dependencies[target] = true
		return
	}
	for _, scheme := range []string{"file:", "link:", "portal:"} {
		dir, ok := strings.CutPrefix(version, scheme)
		if !ok || strings.HasSuffix(dir, ".tgz") || strings.HasSuffix(dir, ".tar.gz") {
			continue // an archive is installed like any other package
		}
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(p.root, filepath.FromSlash(dir))
		}
		if rel, inside := p.relative(dir); inside {
			p.local[name] = rel
		}
	}
}

// relative returns a slash-separated path below the root for name.
func (p *tsProject) relative(name string) (rel string, inside bool) {
	rel, err := filepath.Rel(p.root, name)
	if err != nil || !filepath.IsLocal(rel) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

// Directories at the root that hold installed or generated code. A layer that
// imports from them is still reported.
var generatedDirs = []string{"node_modules", "dist", "build", "out", "coverage"}

// read collects the project's source files, and reports whatever would keep
// code from being seen.
func (p *tsProject) read() ([]Violation, error) {
	var violations []Violation
	err := filepath.WalkDir(p.root, func(name string, entry fs.DirEntry, err error) error {
		file, _ := p.relative(name)
		if file == "." {
			return err
		}
		layer := p.layerOf(file)
		optional := layer == "" && !p.holdsLayers(file)
		if err != nil {
			if optional && errors.Is(err, fs.ErrPermission) {
				return filepath.SkipDir
			}
			return err
		}
		hidden := func(why string) {
			violations = append(violations, Violation{Rule: RuleLayout, File: file, Message: why})
		}
		switch {
		case entry.IsDir() && optional:
			if strings.HasPrefix(entry.Name(), ".") || entry.Name() == "node_modules" || slices.Contains(generatedDirs, file) {
				return filepath.SkipDir
			}
			nested, err := readPackage(filepath.Join(name, packageFile))
			if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) {
				return nil
			}
			// A project of its own, as long as no layer imports it.
			if err == nil && nested.name != "" {
				p.local[nested.name] = file
			}
			return filepath.SkipDir
		case entry.IsDir():
			if entry.Name() == "node_modules" {
				hidden("packages may only be installed in the project root")
				return filepath.SkipDir
			}
			// It would give imports below it another meaning.
			if _, err := os.Lstat(filepath.Join(name, packageFile)); err == nil {
				hidden("only the project root may have a " + packageFile)
			}
			return nil
		case !entry.Type().IsRegular():
			if isTypeScript(file) || (!optional && leadsToCode(name, isTypeScript)) {
				hidden("a link hides the code behind it from this check")
			}
			return nil
		case !isTypeScript(file):
			return nil
		case !strings.Contains(file, "/") && isToolFile(file):
			return nil // which no layer may import
		case path.Ext(file) != strings.ToLower(path.Ext(file)) || strings.Contains(file, "*"):
			hidden("write the extension in lower case and leave out *, so that every tool reads this file")
			return nil
		}
		source, err := os.ReadFile(name) // #nosec G304 G122 -- reading the user's project is the point
		if err != nil {
			return err
		}
		jsx := strings.HasSuffix(file, "x") || strings.HasSuffix(file, ".js")
		imports, complete := tsimport.Find(string(source), jsx)
		if !complete && !jsx { // JSX can hold a lone backtick
			violations = append(violations, Violation{
				Rule: RuleSyntax, File: file, Message: "a template or comment does not end, so imports may be missing",
			})
		}
		p.files = append(p.files, tsFile{path: file, imports: imports})
		return nil
	})
	return violations, err
}

// isToolFile reports whether a file in the project root only sets up a tool.
func isToolFile(name string) bool {
	return strings.HasPrefix(name, ".") || strings.HasSuffix(name, ".d.ts") ||
		strings.Contains(name, ".config.") || strings.Contains(name, ".setup.")
}

// origin is what identifies an import: the same path can mean different things
// in different directories.
type origin struct{ dir, path string }

type ownResolve struct{} // marks requests that come from resolve itself

// resolve finds the files that imports lead to, with a bundler's resolver, so
// that links are followed. Imports that lead nowhere are left out. It does so
// with the given options for tsconfig.json, because the type checker follows
// the paths in there and Node.js does not.
//
// It also parses every file, which reports syntax errors and adds imports that
// the scanner missed.
func (p *tsProject) resolve(tsconfig, tsconfigRaw string) (resolved map[origin]string, broken []Violation, err error) {
	resolved = map[origin]string{}
	if len(p.files) == 0 {
		return resolved, nil, nil
	}
	var entries []api.EntryPoint
	for i, file := range p.files {
		// Numbered outputs, because a.ts and a.js would share one.
		entries = append(entries, api.EntryPoint{InputPath: "./" + file.path, OutputPath: strconv.Itoa(i)})
	}
	var mu sync.Mutex // the parser reports imports from several goroutines
	plugin := api.Plugin{Name: "northstar", Setup: func(build api.PluginBuild) {
		tried := map[origin]bool{}
		find := func(dir, specifier string) {
			for _, from := range append(p.targetsOf(specifier), origin{dir, specifier}) {
				if tried[from] || from.path == "" || misread(from.path) {
					continue
				}
				tried[from] = true
				result := build.Resolve(from.path, api.ResolveOptions{
					ResolveDir: filepath.Join(p.root, filepath.FromSlash(from.dir)),
					Kind:       api.ResolveJSImportStatement, PluginData: ownResolve{},
				})
				if len(result.Errors) == 0 && !result.External {
					resolved[from] = result.Path
				}
			}
		}
		build.OnStart(func() (api.OnStartResult, error) {
			mu.Lock()
			defer mu.Unlock()
			for _, file := range p.files {
				for _, imp := range file.imports {
					find(path.Dir(file.path), imp.Path)
				}
			}
			return api.OnStartResult{}, nil
		})
		build.OnResolve(api.OnResolveOptions{Filter: ".*"}, func(args api.OnResolveArgs) (api.OnResolveResult, error) {
			if _, own := args.PluginData.(ownResolve); own || args.Kind == api.ResolveEntryPoint {
				return api.OnResolveResult{}, nil
			}
			mu.Lock()
			defer mu.Unlock()
			name, inside := p.relative(args.Importer)
			if file := p.scanned[name]; inside && file != nil {
				if !slices.ContainsFunc(file.imports, func(i tsimport.Import) bool { return i.Path == args.Path }) {
					file.imports = append(file.imports, tsimport.Import{Path: args.Path})
					find(path.Dir(name), args.Path)
				}
			}
			return api.OnResolveResult{Path: args.Path, External: true}, nil
		})
	}}
	options := api.BuildOptions{
		AbsWorkingDir: p.root, EntryPointsAdvanced: entries, Outdir: "nothing-is-written", Write: false,
		Bundle: true, Platform: api.PlatformNode, Format: api.FormatESModule, LogLevel: api.LogLevelSilent,
		Tsconfig: tsconfig, TsconfigRaw: tsconfigRaw,
		Loader:      map[string]api.Loader{".js": api.LoaderJSX},
		Plugins:     []api.Plugin{plugin},
		LogOverride: map[string]api.LogLevel{},
	}
	for _, id := range computedImports {
		options.LogOverride[id] = api.LogLevelWarning
	}
	result := api.Build(options)
	for _, message := range result.Warnings {
		at := message.Location
		if at == nil || !slices.Contains(computedImports, message.ID) ||
			strings.HasSuffix(strings.TrimSpace(at.LineText[:min(at.Column, len(at.LineText))]), "typeof") {
			continue
		}
		if file := p.scanned[filepath.ToSlash(at.File)]; file != nil {
			if computed := (tsimport.Import{Line: at.Line}); !slices.Contains(file.imports, computed) {
				file.imports = append(file.imports, computed)
			}
		}
	}
	for _, message := range result.Errors {
		if message.Location == nil {
			return nil, nil, fmt.Errorf("read the project's imports: %s", message.Text)
		}
		broken = append(broken, Violation{
			Rule: RuleSyntax, File: filepath.ToSlash(message.Location.File), Line: message.Location.Line, Message: message.Text,
		})
	}
	return resolved, broken, nil
}

// computedImports are esbuild's names for imports of an unknown path.
var computedImports = []string{"unsupported-dynamic-import", "unsupported-require-call", "indirect-require"}

// misread reports whether Node.js, which treats import paths as URLs, could
// read a path in another way than as a file name.
func misread(specifier string) bool {
	rest := strings.TrimPrefix(specifier, "#")
	if strings.ContainsAny(rest, `?#%\`) || strings.Contains(rest, "//") || strings.ContainsFunc(rest, unicode.IsControl) {
		return true
	}
	if strings.HasPrefix(specifier, ".") || strings.HasPrefix(specifier, "/") {
		return false
	}
	return slices.ContainsFunc(strings.Split(rest, "/"), func(part string) bool { return part == "." || part == ".." })
}

func (p *tsProject) checkFile(file tsFile, byNode, byTypes map[origin]string) []Violation {
	var violations []Violation
	from := p.layerOf(file.path)
	if from == "" {
		violations = append(violations, outside(file.path))
	}
	dir := path.Dir(file.path)
	for _, imp := range file.imports {
		report := at(file.path, imp.Line, &violations)
		if imp.Path == "" {
			layer := p.manifest.Layers[from]
			if from != "" && (!slices.Contains(layer.MayImport, manifest.Any) || !slices.Contains(layer.External, manifest.Any)) {
				report(RuleImport, "the path of this import is computed, so its layer is unknown; use a plain string")
			}
			continue
		}
		for _, place := range p.placesOf(origin{dir, imp.Path}, byNode, byTypes) {
			p.checkPlace(file.path, place, report)
		}
	}
	return violations
}

// place is what an import can lead to: a file in this project, a package, or
// neither, with the problem.
type place struct{ file, pkg, problem, specifier string }

func (p *tsProject) checkPlace(file string, to place, report reporter) {
	from := p.layerOf(file)
	if to.pkg != "" {
		p.confined(file, to.pkg, report)
	}
	switch {
	case from == "": // Reported by checkFile; there is no layer whose rules apply.
	case to.problem != "":
		report(RuleImport, "layer %s may not import %s, %s", from, to.specifier, to.problem)
	case to.pkg != "":
		if _, builtin := node.Builtin(to.pkg); !builtin && !p.allowsExternal(from, to.pkg) {
			report(RuleImport, "layer %s may not import %s", from, to.pkg)
		}
	case to.file == packageFile: // data that any code may read
	default:
		p.between(path.Dir(file), path.Dir(to.file), to.file, report)
	}
}

// placesOf returns every place that an import can lead to. Node.js, the type
// checker, and other tools can disagree, and the rules hold for all of them.
func (p *tsProject) placesOf(from origin, byNode, byTypes map[origin]string) []place {
	specifier := from.path
	problem := func(why string) []place { return []place{{specifier: specifier, problem: why}} }
	if name, ok := node.Builtin(specifier); ok {
		return []place{{pkg: name}}
	}
	switch {
	case strings.HasPrefix(specifier, "/"):
		return problem("an absolute path")
	case strings.Contains(specifier, ":"):
		return problem("a URL")
	case misread(specifier):
		return problem("a path that tools read in different ways; use plain names")
	case strings.HasPrefix(specifier, "."):
		return p.pathPlaces(from, byNode[from], byTypes[from])
	}

	var places []place
	if p.isDefined(specifier) {
		for _, target := range p.targetsOf(specifier) {
			if target.path != specifier {
				places = append(places, p.placesOf(target, byNode, byTypes)...)
			}
		}
	} else if p.installed[node.PackageOf(specifier)] && p.local[node.PackageOf(specifier)] == "" {
		places = p.packagePlaces(specifier)
	}
	for _, found := range []string{byNode[from], byTypes[from]} {
		if found != "" {
			places = append(places, p.foundPlaces(specifier, found)...)
		}
	}
	if len(places) > 0 {
		return places
	}
	if p.isDefined(specifier) {
		return problem("which " + packageFile + " does not define")
	}
	name := node.PackageOf(specifier)
	if base, ok := p.local[name]; ok {
		return []place{{file: path.Join(base, strings.TrimPrefix(specifier, name), "index")}}
	}
	return p.packagePlaces(specifier)
}

// pathPlaces are the files that a relative path can mean. Tools try extensions
// and directories in different orders.
func (p *tsProject) pathPlaces(from origin, found ...string) []place {
	var places []place
	for _, file := range found {
		if file != "" {
			places = append(places, p.foundPlaces(from.path, file)...)
		}
	}
	target := path.Join(from.dir, from.path)
	if target == ".." || strings.HasPrefix(target, "../") {
		if len(places) == 0 {
			places = []place{{specifier: from.path, problem: "which is outside the project"}}
		}
		return places
	}
	for _, stem := range []string{target, strings.TrimSuffix(target, path.Ext(target)), target + "/index"} {
		for _, extension := range slices.Concat([]string{""}, codeExtensions, []string{".d.ts", ".d.mts", ".d.cts"}) {
			// "a.js" stands for a.ts, but not for a file "a" or "a/index.ts".
			if file := stem + extension; p.scanned[file] != nil && (extension != "" || stem == target) {
				places = append(places, place{file: file})
			}
		}
	}
	if len(places) == 0 {
		return []place{{specifier: from.path, problem: "which does not exist"}}
	}
	return places
}

// foundPlaces says what the file is that a resolver found.
func (p *tsProject) foundPlaces(specifier, found string) []place {
	file, inside := p.relative(found)
	if !inside {
		file = filepath.ToSlash(found)
	}
	if i := strings.LastIndex("/"+file, "/node_modules/"); i >= 0 {
		installed := file[i+len("node_modules/"):]
		if node.PackageOf(installed) != node.PackageOf(specifier) {
			specifier = installed // reached through a path or an alias
		}
		return p.packagePlaces(specifier)
	}
	if !inside {
		return []place{{specifier: specifier, problem: "which is outside the project"}}
	}
	// Its own imports must have been checked too.
	if p.layerOf(file) != "" && p.scanned[file] == nil && !slices.Contains(dataExtensions, path.Ext(file)) {
		return []place{{specifier: specifier, problem: "a file that is not checked because of its name"}}
	}
	return []place{{file: file}}
}

// packagePlaces is an npm package, under its real name.
func (p *tsProject) packagePlaces(specifier string) []place {
	name := node.PackageOf(specifier)
	original, ok := p.aliases[name]
	if !ok {
		original = name
		if pkg, err := readPackage(filepath.Join(p.root, "node_modules", filepath.FromSlash(name), packageFile)); err == nil && pkg.name != "" {
			original = pkg.name
		}
		p.aliases[name] = original
	}
	places := []place{{pkg: original + strings.TrimPrefix(specifier, name)}}
	types := "@types/" + strings.ReplaceAll(strings.TrimPrefix(name, "@"), "/", "__")
	if !p.dependencies[name] && !p.dependencies[types] {
		places = append(places, place{specifier: specifier, problem: "which is not a dependency in " + packageFile})
	}
	return places
}

// checkConfine reports entries that cannot match anything.
func (p *tsProject) checkConfine() []Violation {
	var violations []Violation
	for _, entry := range slices.Sorted(maps.Keys(p.manifest.Confine)) {
		pkg := strings.TrimSuffix(entry, manifest.Exact)
		if _, builtin := node.Builtin(pkg); builtin || p.dependencies[node.PackageOf(pkg)] {
			continue
		}
		violations = append(violations, Violation{
			Rule: RuleConfig, File: manifest.FileName, Message: fmt.Sprintf("confine: %s is not a dependency in %s", pkg, packageFile),
		})
	}
	return violations
}
