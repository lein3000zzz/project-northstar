package check

import (
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/lein3000zzz/project-northstar/internal/manifest"
)

// rules applies a manifest to imports, whatever the language.
type rules struct {
	manifest *manifest.Manifest
}

// reporter records a violation at the import being checked.
type reporter func(rule, format string, args ...any)

// confined reports pkg if file may not import it.
func (r rules) confined(file, pkg string, report reporter) {
	for _, entry := range slices.Sorted(maps.Keys(r.manifest.Confine)) {
		if covers(entry, pkg) {
			r.confinedTo(entry, file, pkg, report)
		}
	}
}

// confinedTo reports pkg unless file is in a directory that entry allows.
func (r rules) confinedTo(entry, file, pkg string, report reporter) {
	dirs := r.manifest.Confine[entry]
	if !slices.ContainsFunc(dirs, func(dir string) bool { return within(dir, file) }) {
		report(RuleConfine, "%s may only be imported in %s", pkg, strings.Join(dirs, ", "))
	}
}

// allowsExternal reports whether a layer may import a third-party package.
func (r rules) allowsExternal(layer, pkg string) bool {
	external := r.manifest.Layers[layer].External
	return slices.Contains(external, manifest.Any) ||
		slices.ContainsFunc(external, func(entry string) bool { return covers(entry, pkg) })
}

// between checks an import from one place in the project to another. fromDir
// and toDir are the directories of the code, and target is how to name it.
func (r rules) between(fromDir, toDir, target string, report reporter) {
	from, to := r.layerOf(fromDir), r.layerOf(toDir)
	layer := r.manifest.Layers[from]
	switch {
	case to == "":
		report(RuleImport, "layer %s may not import %s, which is outside every layer", from, target)
		return
	case to != from && !slices.Contains(layer.MayImport, to) && !slices.Contains(layer.MayImport, manifest.Any):
		report(RuleImport, "layer %s may not import %s (layer %s)", from, target, to)
		return
	case to != from || !layer.Isolate:
		return
	}
	fromPart, toPart := part(layer.Path, fromDir), part(layer.Path, toDir)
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
func (r rules) layerOf(name string) string {
	for layer, spec := range r.manifest.Layers {
		if name == spec.Path || within(spec.Path, name) {
			return layer
		}
	}
	return ""
}

// holdsLayers reports whether a layer lies below dir.
func (r rules) holdsLayers(dir string) bool {
	for _, spec := range r.manifest.Layers {
		if within(dir, spec.Path) {
			return true
		}
	}
	return false
}

// outside is the violation for a file that belongs to no layer.
func outside(file string) Violation {
	return Violation{Rule: RuleLayout, File: file, Message: "this file is outside every layer in " + manifest.FileName}
}

func at(file string, line int, violations *[]Violation) reporter {
	return func(rule, format string, args ...any) {
		*violations = append(*violations, Violation{Rule: rule, File: file, Line: line, Message: fmt.Sprintf(format, args...)})
	}
}

// covers reports whether entry names pkg or a package above it. An entry that
// ends in "$" names only itself.
func covers(entry, pkg string) bool {
	if exact, ok := strings.CutSuffix(entry, manifest.Exact); ok {
		return pkg == exact
	}
	return pkg == entry || within(entry, pkg) || strings.HasPrefix(pkg, entry+"::")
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

// leadsToCode reports whether a link points to a directory that contains code,
// perhaps through other links.
func leadsToCode(name string, isCode func(file string) bool) bool {
	return followLink(name, isCode, map[string]bool{})
}

func followLink(name string, isCode func(file string) bool, seen map[string]bool) bool {
	target, err := filepath.EvalSymlinks(name)
	if err != nil || seen[target] {
		return false // The language cannot follow it either, or it is known.
	}
	seen[target] = true
	info, err := os.Stat(target)
	if err != nil || !info.IsDir() {
		return false
	}
	err = filepath.WalkDir(target, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if isCode(path.Base(filepath.ToSlash(name))) || (entry.Type()&fs.ModeSymlink != 0 && followLink(name, isCode, seen)) {
			return fs.ErrExist
		}
		return nil
	})
	return err != nil
}
