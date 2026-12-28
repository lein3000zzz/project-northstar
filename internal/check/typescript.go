package check

import (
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

	"github.com/evanw/esbuild/pkg/api"

	"github.com/lein3000zzz/project-northstar/internal/manifest"
	"github.com/lein3000zzz/project-northstar/internal/node"
	"github.com/lein3000zzz/project-northstar/internal/tsimport"
)

const packageFile = "package.json"

var codeExtensions = []string{".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs"}

func isTypeScript(file string) bool { return slices.Contains(codeExtensions, path.Ext(file)) }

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
}

func readPackage(name string) (p packageJSON, err error) {
	data, err := os.ReadFile(name) // #nosec G304 -- fixed name in the user's project
	if err != nil {
		return p, err
	}
	if err := json.Unmarshal(data, &p); err != nil {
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
	}
	if pkg.Name != "" {
		p.local[pkg.Name] = "."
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
			return nil
		case !entry.Type().IsRegular():
			if isTypeScript(file) || (!optional && leadsToCode(name, isTypeScript)) {
				hidden("a link hides the code behind it from this check")
			}
			return nil
		case !isTypeScript(file):
			return nil
		case !strings.Contains(file, "/") && strings.Contains(file, ".config."):
			return nil // settings of a tool, which no layer may import
		}
		source, err := os.ReadFile(name) // #nosec G304 G122 -- reading the user's project is the point
		if err != nil {
			return err
		}
		p.files = append(p.files, tsFile{path: file, imports: tsimport.Find(string(source))})
		return nil
	})
	return violations, err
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
	index := map[string]*tsFile{}
	var entries []api.EntryPoint
	for i := range p.files {
		file := &p.files[i]
		index[file.path] = file
		// Numbered outputs, because a.ts and a.js would share one.
		entries = append(entries, api.EntryPoint{InputPath: "./" + file.path, OutputPath: strconv.Itoa(i)})
	}
	var mu sync.Mutex // the parser reports imports from several goroutines
	plugin := api.Plugin{Name: "northstar", Setup: func(build api.PluginBuild) {
		find := func(from origin) {
			if _, done := resolved[from]; done || from.path == "" {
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
					find(origin{path.Dir(file.path), imp.Path})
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
			if name, inside := p.relative(args.Importer); inside && index[name] != nil {
				file := index[name]
				if !slices.ContainsFunc(file.imports, func(i tsimport.Import) bool { return i.Path == args.Path }) {
					file.imports = append(file.imports, tsimport.Import{Path: args.Path})
					find(origin{path.Dir(name), args.Path})
				}
			}
			return api.OnResolveResult{Path: args.Path, External: true}, nil
		})
	}}
	result := api.Build(api.BuildOptions{
		AbsWorkingDir: p.root, EntryPointsAdvanced: entries, Outdir: "nothing-is-written", Write: false,
		Bundle: true, Platform: api.PlatformNode, Format: api.FormatESModule, LogLevel: api.LogLevelSilent,
		Loader:  map[string]api.Loader{".js": api.LoaderJSX},
		Plugins: []api.Plugin{plugin},
	})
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
		if name, ok := node.Builtin(imp.Path); ok {
			p.confined(file.path, name, report)
			continue
		}
		target, pkg, problem := p.locate(dir, imp.Path, resolved[origin{dir, imp.Path}])
		if pkg != "" {
			p.confined(file.path, pkg, report)
		}
		switch {
		case from == "": // Reported above; there is no layer whose rules apply.
		case problem != "":
			report(RuleImport, "layer %s may not import %s, %s", from, imp.Path, problem)
		case pkg != "":
			if !p.allowsExternal(from, pkg) {
				report(RuleImport, "layer %s may not import %s", from, pkg)
			}
		default:
			toDir := target
			if p.manifest.Layers[p.layerOf(target)].Path != target {
				toDir = path.Dir(target)
			}
			p.between(dir, toDir, target, report)
		}
	}
	return violations
}

// locate says what an import refers to: a file in this project, a third-party
// package, or neither, with the problem. found is where the resolver ended up,
// if anywhere.
func (p *tsProject) locate(dir, specifier, found string) (target, pkg, problem string) {
	isPath := strings.HasPrefix(specifier, ".") || strings.HasPrefix(specifier, "/")
	name := node.PackageOf(specifier)
	switch {
	case found != "":
		rel, inside := p.relative(found)
		if i := strings.LastIndex("/"+filepath.ToSlash(found), "/node_modules/"); i >= 0 {
			installed := filepath.ToSlash(found)[i+len("node_modules/"):]
			if node.PackageOf(installed) != name || isPath {
				specifier = installed // reached through a path or an alias
			}
			return "", p.real(specifier), ""
		}
		if !inside {
			return "", "", "which is outside the project"
		}
		return rel, "", ""
	case strings.HasPrefix(specifier, "/"):
		return "", "", "an absolute path"
	case isPath:
		// Not there yet, or only a declaration file. The path says enough.
		target = path.Join(dir, specifier)
		if target == ".." || strings.HasPrefix(target, "../") {
			return "", "", "which is outside the project"
		}
		return target, "", ""
	case strings.HasPrefix(specifier, "#"):
		return "", "", "which leads nowhere"
	case strings.Contains(specifier, ":"):
		return "", "", "a URL"
	}
	if base, ok := p.local[name]; ok {
		return path.Join(base, strings.TrimPrefix(specifier, name)), "", ""
	}
	return "", p.real(specifier), ""
}

// real replaces a name that package.json gives to another package.
func (p *tsProject) real(specifier string) string {
	name := node.PackageOf(specifier)
	if target, ok := p.aliases[name]; ok {
		return target + strings.TrimPrefix(specifier, name)
	}
	return specifier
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
