package guard

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/lein3000zzz/project-northstar/internal/manifest"
	"github.com/lein3000zzz/project-northstar/internal/node"
)

// DependencyCruiserFile is the configuration generated for TypeScript projects.
const DependencyCruiserFile = Dir + "/dependency-cruiser.cjs"

type cruiserFile struct {
	Forbidden []cruiserRule  `json:"forbidden"`
	Options   cruiserOptions `json:"options"`
}

type cruiserRule struct {
	Name     string       `json:"name"`
	Comment  string       `json:"comment"`
	Severity string       `json:"severity"`
	From     cruiserMatch `json:"from"`
	To       cruiserMatch `json:"to"`
}

type cruiserMatch struct {
	Path               []string `json:"path,omitempty"`
	PathNot            []string `json:"pathNot,omitempty"`
	DependencyTypesNot []string `json:"dependencyTypesNot,omitempty"`
}

type cruiserOptions struct {
	// Without this, imports that only concern types are not seen.
	TSPreCompilationDeps bool         `json:"tsPreCompilationDeps"`
	TSConfig             cruiserTS    `json:"tsConfig"`
	DoNotFollow          cruiserMatch `json:"doNotFollow"`
}

type cruiserTS struct {
	FileName string `json:"fileName"`
}

const installed = "(^|/)node_modules/"

func typeScriptFiles(m *manifest.Manifest) (map[string][]byte, error) {
	if err := validateNodePackages(m); err != nil {
		return nil, fmt.Errorf("invalid %s: %w", manifest.FileName, err)
	}
	var buf bytes.Buffer
	buf.WriteString(strings.ReplaceAll(header, "# ", "// ") + "module.exports = ")
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(dependencyCruiser(m)); err != nil {
		return nil, fmt.Errorf("encode %s: %w", DependencyCruiserFile, err)
	}
	return map[string][]byte{DependencyCruiserFile: bytes.TrimSuffix(buf.Bytes(), []byte("\n"))}, nil
}

func dependencyCruiser(m *manifest.Manifest) cruiserFile {
	file := cruiserFile{Forbidden: []cruiserRule{}, Options: cruiserOptions{
		TSPreCompilationDeps: true,
		TSConfig:             cruiserTS{FileName: "tsconfig.json"},
		DoNotFollow:          cruiserMatch{Path: []string{installed}},
	}}
	forbid := func(name, comment string, from, to cruiserMatch) {
		file.Forbidden = append(file.Forbidden, cruiserRule{name, comment, "error", from, to})
	}
	below := func(dir string) string { return "^" + regexp.QuoteMeta(dir) + "/" }

	var layers []string
	for _, name := range m.LayerNames() {
		layers = append(layers, below(m.Layers[name].Path))
	}
	forbid("outside-layers", "Code outside every layer may not be imported.",
		cruiserMatch{Path: layers}, cruiserMatch{PathNot: append(slices.Clone(layers), installed, `^package\.json$`), DependencyTypesNot: []string{"core"}})
	for _, name := range m.LayerNames() {
		layer := m.Layers[name]
		from := cruiserMatch{Path: []string{below(layer.Path)}}
		if !slices.Contains(layer.MayImport, manifest.Any) {
			var others []string
			for _, other := range m.LayerNames() {
				if other != name && !slices.Contains(layer.MayImport, other) {
					others = append(others, below(m.Layers[other].Path))
				}
			}
			if len(others) > 0 {
				forbid(name+"-layers", "Layer "+name+" may only import: "+list(layer.MayImport)+".", from, cruiserMatch{Path: others})
			}
		}
		if !slices.Contains(layer.External, manifest.Any) {
			to := cruiserMatch{Path: []string{installed}}
			for _, pkg := range slices.Sorted(slices.Values(layer.External)) {
				to.PathNot = append(to.PathNot, installedPackage(pkg))
			}
			forbid(name+"-packages", "Layer "+name+" may only import these packages: "+list(layer.External)+".", from, to)
		}
		if layer.Isolate {
			forbid(name+"-isolate", "Parts of layer "+name+" may not import each other.",
				cruiserMatch{Path: []string{below(layer.Path) + "([^/]+)/"}},
				cruiserMatch{Path: []string{below(layer.Path) + "[^/]+/"}, PathNot: []string{below(layer.Path) + "$1/"}})
			forbid(name+"-isolate-root", "The root of layer "+name+" may not import its parts.",
				cruiserMatch{Path: []string{below(layer.Path) + "[^/]+$"}},
				cruiserMatch{Path: []string{below(layer.Path) + "[^/]+/"}})
		}
	}
	for i, pkg := range slices.Sorted(maps.Keys(m.Confine)) {
		from := cruiserMatch{}
		for _, dir := range m.Confine[pkg] {
			from.PathNot = append(from.PathNot, below(dir))
		}
		to := installedPackage(pkg)
		if name, ok := node.Builtin(strings.TrimSuffix(pkg, manifest.Exact)); ok {
			to = "^(node:)?" + regexp.QuoteMeta(strings.TrimPrefix(name, "node:")) + end(pkg)
		}
		forbid(fmt.Sprintf("confine-%d", i+1), pkg+" is only allowed in "+strings.Join(m.Confine[pkg], ", ")+".",
			from, cruiserMatch{Path: []string{to}})
	}
	return file
}

func list(names []string) string {
	if len(names) == 0 {
		return "nothing"
	}
	return strings.Join(names, ", ")
}

// installedPackage matches the files of an npm package, or of its types.
func installedPackage(pkg string) string {
	// Files do not follow the names that a package exports, so a path below a
	// package is widened to the package.
	return installed + "(@types/)?" + regexp.QuoteMeta(node.PackageOf(strings.TrimSuffix(pkg, manifest.Exact))) + "/"
}

func end(pkg string) string {
	if strings.HasSuffix(pkg, manifest.Exact) {
		return "$"
	}
	return "(/|$)"
}

// validateNodePackages rejects package names that could never match an import.
func validateNodePackages(m *manifest.Manifest) error {
	var errs []error
	for _, name := range m.LayerNames() {
		for _, pkg := range m.Layers[name].External {
			if pkg != manifest.Any && !node.IsPackagePath(pkg) {
				errs = append(errs, fmt.Errorf("layers.%s.external: %q is not a package name", name, pkg))
			}
		}
	}
	for _, pkg := range slices.Sorted(maps.Keys(m.Confine)) {
		name := strings.TrimSuffix(pkg, manifest.Exact)
		full, builtin := node.Builtin(name)
		switch {
		case builtin && full != name:
			errs = append(errs, fmt.Errorf("confine: write %s as %s", pkg, strings.Replace(pkg, name, full, 1)))
		case !builtin && !node.IsPackagePath(name):
			errs = append(errs, fmt.Errorf("confine: %q is not a package name", pkg))
		}
	}
	return errors.Join(errs...)
}
