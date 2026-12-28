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
	// aliases maps names in package.json to the package they stand for.
	aliases      map[string]string
	dependencies map[string]bool
	// subpaths is the "imports" field of package.json, with every target of
	// each entry, because which one is used depends on who asks.
	subpaths map[string][]string
	scanned  map[string]*tsFile
}

type tsFile struct {
	path    string // slash-separated, relative to the project root
	imports []tsimport.Import
}

type packageJSON struct {
	Name                 string            `json:"name"`
	Dependencies         map[string]string `json:"dependencies"`
	DevDependencies      map[string]string `json:"devDependencies"`
	PeerDependencies     map[string]string `json:"peerDependencies"`
	OptionalDependencies map[string]string `json:"optionalDependencies"`
	Imports              map[string]any    `json:"imports"`
	Exports              any               `json:"exports"`
}

func readPackage(name string) (p packageJSON, err error) {
	data, err := os.ReadFile(name) // #nosec G304 -- fixed name in the user's project
	if err != nil {
		return p, err
	}
	if err := json.Unmarshal(bytes.TrimPrefix(data, []byte("\uFEFF")), &p); err != nil {
		return p, fmt.Errorf("parse %s: %w", name, err)
	}
	return p, nil
}

func checkTypeScript(root string, m *manifest.Manifest) ([]Violation, error) {
	pkg, err := readPackage(filepath.Join(root, packageFile))
	if err != nil {
		return nil, err
	}
	p := tsProject{
		rules: rules{m}, root: root,
		local: map[string]string{}, aliases: map[string]string{}, dependencies: map[string]bool{},
		subpaths: map[string][]string{}, scanned: map[string]*tsFile{},
	}
	if pkg.Name != "" && pkg.Exports != nil {
		p.local[pkg.Name] = "." // Only then can it import itself by name.
	}
	for name, value := range pkg.Imports {
		p.subpaths[name] = allTargets(value)
	}
	for _, group := range []map[string]string{pkg.Dependencies, pkg.DevDependencies, pkg.PeerDependencies, pkg.OptionalDependencies} {
		for name, version := range group {
			p.addDependency(name, version)
		}
	}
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
	resolved, broken, err := p.resolve()
	if err != nil {
		return nil, err
	}
	violations = append(violations, broken...)
	violations = append(violations, p.checkConfine()...)
	for _, file := range p.files {
		violations = append(violations, p.checkFile(file, resolved)...)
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

// expand returns what a specifier can stand for. Only those that start with
// "#" stand for something else, relative to the project root.
func (p *tsProject) expand(dir, specifier string) []origin {
	if !strings.HasPrefix(specifier, "#") {
		return []origin{{dir, specifier}}
	}
	targets, middle, longest := p.subpaths[specifier], "", -1
	if targets == nil {
		for pattern, candidates := range p.subpaths {
			before, after, ok := strings.Cut(pattern, "*")
			if ok && len(before) > longest && len(specifier) >= len(before)+len(after) &&
				strings.HasPrefix(specifier, before) && strings.HasSuffix(specifier, after) {
				targets, longest = candidates, len(before)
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

func (p *tsProject) addDependency(name, version string) {
	p.dependencies[name] = true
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
		if !ok {
			continue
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
			if err == nil && nested.Name != "" {
				p.local[nested.Name] = file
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
		imports, complete := tsimport.Find(string(source))
		if !complete && !strings.HasSuffix(file, "x") { // JSX can hold a lone backtick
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
// that aliases and links are followed. An import that leads nowhere maps to "".
// It also parses every file, which reports syntax errors and adds imports that
// the scanner missed.
func (p *tsProject) resolve() (resolved map[origin]string, broken []Violation, err error) {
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
		find := func(from origin) {
			if _, done := resolved[from]; done || from.path == "" || misread(from.path) {
				return
			}
			resolved[from] = ""
			result := build.Resolve(from.path, api.ResolveOptions{
				ResolveDir: filepath.Join(p.root, filepath.FromSlash(from.dir)),
				Kind:       api.ResolveJSImportStatement, PluginData: ownResolve{},
			})
			if len(result.Errors) == 0 && !result.External {
				resolved[from] = result.Path
			}
		}
		build.OnStart(func() (api.OnStartResult, error) {
			mu.Lock()
			defer mu.Unlock()
			for _, file := range p.files {
				for _, imp := range file.imports {
					for _, from := range p.expand(path.Dir(file.path), imp.Path) {
						find(from)
					}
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
					for _, from := range p.expand(path.Dir(name), args.Path) {
						find(from)
					}
				}
			}
			return api.OnResolveResult{Path: args.Path, External: true}, nil
		})
	}}
	options := api.BuildOptions{
		AbsWorkingDir: p.root, EntryPointsAdvanced: entries, Outdir: "nothing-is-written", Write: false,
		Bundle: true, Platform: api.PlatformNode, Format: api.FormatESModule, LogLevel: api.LogLevelSilent,
		Loader:      map[string]api.Loader{".js": api.LoaderJSX},
		Plugins:     []api.Plugin{plugin},
		LogOverride: map[string]api.LogLevel{},
	}
	for _, id := range computedImports {
		options.LogOverride[id] = api.LogLevelWarning
	}
	// Only the root's settings count. Node.js ignores them all, so others could
	// make this check see something else than what runs.
	if _, err := os.Stat(filepath.Join(p.root, "tsconfig.json")); err == nil {
		options.Tsconfig = "tsconfig.json"
	} else {
		options.TsconfigRaw = "{}"
	}
	result := api.Build(options)
	for _, message := range result.Warnings {
		if slices.Contains(computedImports, message.ID) && message.Location != nil {
			if file := p.scanned[filepath.ToSlash(message.Location.File)]; file != nil {
				file.imports = append(file.imports, tsimport.Import{Line: message.Location.Line})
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

func (p *tsProject) checkFile(file tsFile, resolved map[origin]string) []Violation {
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
		origins := p.expand(dir, imp.Path)
		if len(origins) == 0 && from != "" {
			report(RuleImport, "layer %s may not import %s, which is not in the imports of %s", from, imp.Path, packageFile)
		}
		for _, o := range origins {
			for _, place := range p.locate(o, resolved[o]) {
				p.checkPlace(file.path, place, report)
			}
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
	default:
		p.between(path.Dir(file), path.Dir(to.file), to.file, report)
	}
}

// locate says where an import leads. found is where the resolver ended up, if
// anywhere.
func (p *tsProject) locate(from origin, found string) []place {
	specifier := from.path
	problem := func(why string) []place { return []place{{specifier: specifier, problem: why}} }
	if name, ok := node.Builtin(specifier); ok {
		return []place{{pkg: name}}
	}
	isPath := strings.HasPrefix(specifier, ".")
	switch {
	case strings.HasPrefix(specifier, "/"):
		return problem("an absolute path")
	case strings.Contains(specifier, ":"):
		return problem("a URL")
	case misread(specifier):
		return problem("a path that tools read in different ways; use plain names")
	}

	rel, inside := "", false
	if found != "" {
		if rel, inside = p.relative(found); !inside {
			rel = filepath.ToSlash(found)
		}
		if i := strings.LastIndex("/"+rel, "/node_modules/"); i >= 0 {
			installed := rel[i+len("node_modules/"):]
			if isPath || node.PackageOf(installed) != node.PackageOf(specifier) {
				specifier = installed // reached through a path or an alias
			}
			return p.packagePlace(specifier)
		}
	}
	name := node.PackageOf(specifier)
	if _, local := p.local[name]; !isPath && p.dependencies[name] && !local {
		// Node.js looks nowhere else, but the type checker may.
		places := p.packagePlace(specifier)
		if inside {
			places = append(places, p.filePlace(specifier, rel))
		}
		return places
	}
	switch {
	case inside:
		return []place{p.filePlace(specifier, rel)}
	case found != "":
		return problem("which is outside the project")
	case isPath:
		target := path.Join(from.dir, specifier)
		if target == ".." || strings.HasPrefix(target, "../") {
			return problem("which is outside the project")
		}
		// The code may be missing while there is a declaration of it.
		declaration := strings.TrimSuffix(target, path.Ext(target)) + ".d.ts"
		if p.scanned[declaration] != nil {
			return []place{{file: declaration}}
		}
		return problem("which does not exist")
	}
	if base, ok := p.local[name]; ok {
		return []place{{file: path.Join(base, strings.TrimPrefix(specifier, name), "index")}}
	}
	return p.packagePlace(specifier)
}

// filePlace is a file in this project. Its imports must have been checked too.
func (p *tsProject) filePlace(specifier, file string) place {
	if p.layerOf(file) != "" && p.scanned[file] == nil && !slices.Contains(dataExtensions, path.Ext(file)) {
		return place{specifier: specifier, problem: "a file that is not checked because of its name"}
	}
	return place{file: file}
}

// packagePlace is an npm package, under its real name.
func (p *tsProject) packagePlace(specifier string) []place {
	name := node.PackageOf(specifier)
	types := "@types/" + strings.ReplaceAll(strings.TrimPrefix(name, "@"), "/", "__")
	if !p.dependencies[name] && !p.dependencies[types] {
		return []place{{pkg: specifier}, {specifier: specifier, problem: "which is not a dependency in " + packageFile}}
	}
	if target, ok := p.aliases[name]; ok {
		specifier = target + strings.TrimPrefix(specifier, name)
	}
	return []place{{pkg: specifier}}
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
