package check

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/lein3000zzz/project-northstar/internal/manifest"
	"github.com/lein3000zzz/project-northstar/internal/rustsource"
)

const cargoFile = "Cargo.toml"

func isRust(file string) bool { return strings.EqualFold(path.Ext(file), ".rs") }

// cargoMetadata is the part of Cargo's description of a workspace that we use.
type cargoMetadata struct {
	Packages  []cargoPackage `json:"packages"`
	Target    string         `json:"target_directory"`
	Workspace string         `json:"workspace_root"`
}

type cargoPackage struct {
	Name         string `json:"name"`
	Manifest     string `json:"manifest_path"`
	Dependencies []struct {
		Name string `json:"name"`
		Kind string `json:"kind"` // "dev", "build", or empty
		Path string `json:"path"`
	} `json:"dependencies"`
	Targets []struct {
		Kind   []string `json:"kind"`
		Source string   `json:"src_path"`
	} `json:"targets"`
}

// rustProject checks that crates only depend on what their layer may, which the
// compiler then enforces, and that no source file gets around it.
type rustProject struct {
	rules
	root       string
	target     string          // the build directory
	crates     map[string]bool // directories of the workspace's crates
	names      map[string]bool // their names
	violations []Violation
}

func checkRust(ctx context.Context, root string, m *manifest.Manifest) ([]Violation, error) {
	metadata, err := readCargo(ctx, root)
	if err != nil {
		return nil, err
	}
	p := rustProject{rules: rules{m}, root: asCargoSees(root, metadata), crates: map[string]bool{}, names: map[string]bool{}}
	p.target, _ = p.relative(metadata.Target)
	for _, crate := range metadata.Packages {
		if dir, inside := p.relative(filepath.Dir(crate.Manifest)); inside {
			p.crates[dir] = true
			p.names[crate.Name] = true
		}
	}
	used := map[string]bool{}
	for _, crate := range metadata.Packages {
		p.checkCrate(crate, used)
	}
	if err := p.checkSettings(metadata.Workspace); err != nil {
		return nil, err
	}
	for _, entry := range slices.Sorted(maps.Keys(m.Confine)) {
		if name := strings.TrimSuffix(entry, manifest.Exact); !isStd(name) && !used[name] {
			p.report(manifest.FileName)(RuleConfig, "confine: no crate depends on %s", name)
		}
	}
	files, err := p.checkSources()
	if err != nil {
		return nil, err
	}
	if files == 0 && len(p.violations) == 0 {
		return nil, fmt.Errorf("there are no Rust files in %s", root)
	}
	return p.violations, nil
}

// asCargoSees returns root as it is spelled in Cargo's paths. Where file names
// ignore case, the user may have spelled it in another way.
func asCargoSees(root string, metadata cargoMetadata) string {
	want, err := os.Stat(root)
	if err != nil {
		return root
	}
	for _, crate := range metadata.Packages {
		for dir := filepath.Dir(crate.Manifest); ; dir = filepath.Dir(dir) {
			if info, err := os.Stat(dir); err == nil && os.SameFile(info, want) {
				return dir
			}
			if dir == filepath.Dir(dir) {
				break
			}
		}
	}
	return root
}

func readCargo(ctx context.Context, root string) (metadata cargoMetadata, err error) {
	cmd := exec.CommandContext(ctx, "cargo", "metadata", "--no-deps", "--offline", "--format-version", "1")
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		if exit, ok := errors.AsType[*exec.ExitError](err); ok {
			return metadata, fmt.Errorf("cargo metadata: %w: %s", err, strings.TrimSpace(string(exit.Stderr)))
		}
		return metadata, fmt.Errorf("cargo metadata: %w", err)
	}
	if err := json.Unmarshal(out, &metadata); err != nil {
		return metadata, fmt.Errorf("cargo metadata: %w", err)
	}
	return metadata, nil
}

func (p *rustProject) report(file string) reporter { return at(file, 0, &p.violations) }

func (p *rustProject) relative(name string) (rel string, inside bool) {
	rel, err := filepath.Rel(p.root, name)
	if err != nil || !filepath.IsLocal(rel) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

// isStd reports whether a confine entry is a path into the standard library,
// rather than a crate.
func isStd(entry string) bool { return strings.HasPrefix(entry, "std::") }

func (p *rustProject) checkCrate(crate cargoPackage, used map[string]bool) {
	dir, inside := p.relative(filepath.Dir(crate.Manifest))
	if !inside {
		return // another part of a larger workspace
	}
	file := path.Join(dir, cargoFile)
	report := p.report(file)
	layer := p.layerOf(dir)
	if layer == "" {
		p.violations = append(p.violations, outside(file))
	}
	for _, target := range crate.Targets {
		if source, ok := p.relative(target.Source); !ok || !within(dir, source) && dir != "." {
			report(RuleLayout, "crate %s takes code from outside its own directory", crate.Name)
		} else if path.Ext(source) != ".rs" {
			report(RuleLayout, "%s is not checked because of its name; end it in .rs", source)
		}
		if slices.Contains(target.Kind, "proc-macro") && p.isRestricted(file) {
			report(RuleLayout, "crate %s writes code that this check cannot see; keep procedural macros in a layer without limits on std", crate.Name)
		}
	}
	for _, dependency := range crate.Dependencies {
		if dependency.Path != "" {
			target, ok := p.relative(dependency.Path)
			switch {
			case layer == "":
			case ok:
				p.between(dir, target, dependency.Name, report)
			}
			if ok || layer == "" {
				continue
			}
			// A crate outside the project, such as another part of a larger
			// workspace, is third-party code to it.
		}
		if dependency.Path == "" && p.names[dependency.Name] {
			report(RuleImport, "%s is a crate of this project; depend on it by path, so that its layer is known", dependency.Name)
			continue
		}
		used[dependency.Name] = true
		p.confined(file, dependency.Name, report)
		forTests := dependency.Kind == "dev" && slices.ContainsFunc(p.manifest.Layers[layer].TestExternal,
			func(entry string) bool { return entry == manifest.Any || covers(entry, dependency.Name) })
		if layer != "" && !forTests && !p.allowsExternal(layer, dependency.Name) {
			report(RuleImport, "layer %s may not depend on %s", layer, dependency.Name)
		}
	}
}

// isRestricted reports whether part of the standard library is off limits for a
// file.
func (p *rustProject) isRestricted(file string) bool {
	for entry, dirs := range p.manifest.Confine {
		if isStd(entry) && !slices.ContainsFunc(dirs, func(dir string) bool { return within(dir, file) }) {
			return true
		}
	}
	return false
}

// cargoSettings is the part of Cargo.toml and of Cargo's configuration that can
// change what a dependency is.
type cargoSettings struct {
	Patch   map[string]map[string]any `toml:"patch"`
	Replace map[string]any            `toml:"replace"`
	Paths   []string                  `toml:"paths"`
	Env     map[string]any            `toml:"env"`
	Include any                       `toml:"include"`
}

// checkSettings reports settings that swap a third-party crate for code of this
// project, which would then not count as such. They can also be in directories
// above, up to the root of the workspace.
func (p *rustProject) checkSettings(workspace string) error {
	files := []string{filepath.Join(workspace, cargoFile)}
	for dir := p.root; ; dir = filepath.Dir(dir) {
		files = append(files, filepath.Join(dir, ".cargo", "config.toml"), filepath.Join(dir, ".cargo", "config"))
		if dir == filepath.Clean(workspace) || dir == filepath.Dir(dir) {
			break
		}
	}
	seen := map[string]bool{}
	for len(files) > 0 {
		file := files[0]
		files = files[1:]
		if seen[file] {
			continue
		}
		seen[file] = true
		data, err := os.ReadFile(file) // #nosec G304 -- settings of the user's project
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		var settings cargoSettings
		if err := toml.Unmarshal(data, &settings); err != nil {
			return fmt.Errorf("parse %s: %w", file, err)
		}
		p.checkSetting(file, settings)
		if filepath.Base(file) != cargoFile {
			for _, include := range pathsIn(settings.Include) {
				files = append(files, resolveFrom(filepath.Dir(file), include))
			}
		}
	}
	return nil
}

func (p *rustProject) checkSetting(file string, settings cargoSettings) {
	name, err := filepath.Rel(p.root, file)
	if err != nil {
		name = file
	}
	report := p.report(filepath.ToSlash(name))
	if _, ok := settings.Env["OUT_DIR"]; ok {
		report(RuleLayout, "this sets OUT_DIR, which hides where included code comes from")
	}
	replaced := settings.Paths
	for _, group := range append(slices.Collect(maps.Values(settings.Patch)), settings.Replace) {
		for _, crate := range group {
			replaced = append(replaced, pathsIn(crate)...)
		}
	}
	for _, dir := range replaced {
		// Relative to the file in Cargo.toml, and to the directory above
		// .cargo elsewhere.
		for _, base := range []string{filepath.Dir(file), filepath.Dir(filepath.Dir(file))} {
			crate := resolveFrom(base, dir)
			rel, inside := p.relative(crate)
			if _, err := os.Stat(filepath.Join(crate, cargoFile)); err == nil && inside {
				report(RuleLayout, "%s replaces a third-party crate, which hides that it is code of this project", rel)
				break
			}
		}
	}
}

func resolveFrom(base, name string) string {
	if filepath.IsAbs(name) {
		return filepath.Clean(name)
	}
	return filepath.Join(base, filepath.FromSlash(name))
}

// pathsIn returns the paths in a setting that is one, a table with one, or a
// list of either.
func pathsIn(setting any) []string {
	switch v := setting.(type) {
	case string:
		return []string{v}
	case map[string]any:
		return pathsIn(v["path"])
	case []map[string]any:
		var paths []string
		for _, item := range v {
			paths = append(paths, pathsIn(item)...)
		}
		return paths
	case []any:
		var paths []string
		for _, item := range v {
			paths = append(paths, pathsIn(item)...)
		}
		return paths
	}
	return nil
}

// checkSources reads every source file, and reports whatever would keep code
// from being seen. It returns the number of files.
func (p *rustProject) checkSources() (files int, err error) {
	err = filepath.WalkDir(p.root, func(name string, entry fs.DirEntry, err error) error {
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
		switch {
		case entry.IsDir():
			if optional && (strings.HasPrefix(entry.Name(), ".") || file == p.target || isCache(name)) {
				return filepath.SkipDir
			}
			if _, err := os.Lstat(filepath.Join(name, cargoFile)); err == nil && !p.crates[file] {
				if optional {
					return filepath.SkipDir // a project of its own, which no layer may depend on
				}
				p.report(file)(RuleLayout, "this crate is not part of the workspace, which hides it from this check")
			}
			return nil
		case !entry.Type().IsRegular():
			if isRust(file) || (!optional && leadsToCode(name, isRust)) {
				p.report(file)(RuleLayout, "a link hides the code behind it from this check")
			}
			return nil
		case !isRust(file):
			return nil
		case layer == "":
			p.violations = append(p.violations, outside(file))
		case p.crateOf(file) == "":
			p.report(file)(RuleLayout, "this file belongs to no crate of the workspace")
		}
		files++
		source, err := os.ReadFile(name) // #nosec G304 G122 -- reading the user's project is the point
		if err != nil {
			return err
		}
		p.checkSource(file, rustsource.Read(string(source)))
		return nil
	})
	return files, err
}

// isCache reports whether a directory says that it only holds generated files, as
// build directories do.
func isCache(name string) bool {
	_, err := os.Lstat(filepath.Join(name, "CACHEDIR.TAG"))
	return err == nil
}

// crateOf returns the directory of the crate that a file belongs to, or "".
func (p *rustProject) crateOf(file string) string {
	for dir := path.Dir(file); dir != "."; dir = path.Dir(dir) {
		if p.crates[dir] {
			return dir
		}
	}
	return ""
}

// leavesCrate reports whether a path in a source file can lead out of its crate.
func (p *rustProject) leavesCrate(file, target string) bool {
	if strings.HasPrefix(target, "/") || strings.ContainsAny(target, `\:`) {
		return true
	}
	crate := p.crateOf(file)
	depth := strings.Count(strings.TrimPrefix(path.Dir(file), crate), "/")
	target = path.Clean(target)
	for strings.HasPrefix(target, "../") {
		target = target[len("../"):]
		depth--
	}
	return depth < 0
}

func (p *rustProject) checkSource(file string, source rustsource.Source) {
	if !source.Complete {
		p.report(file)(RuleSyntax, "a string or comment does not end, so something may be missing")
	}
	for _, problem := range source.Problems {
		at(file, problem.Line, &p.violations)(RuleLayout, "%s", problem.Text)
	}
	for _, use := range source.Uses {
		report := at(file, use.Line, &p.violations)
		for _, entry := range slices.Sorted(maps.Keys(p.manifest.Confine)) {
			// A module that holds a confined item gives access to it.
			if isStd(entry) && (covers(entry, use.Path) || within(use.Path, entry) || strings.HasPrefix(entry, use.Path+"::")) {
				p.confinedTo(entry, file, use.Path, report)
			}
		}
	}
	for _, inclusion := range source.Inclusions {
		report := at(file, inclusion.Line, &p.violations)
		switch {
		case inclusion.Generated:
		case inclusion.File == "":
			report(RuleLayout, "this includes code from a path that cannot be told; use a module")
		case p.leavesCrate(file, inclusion.File):
			report(RuleLayout, "this includes code from %s, past the dependencies of the crate; depend on its crate instead", inclusion.File)
		case path.Ext(inclusion.File) != ".rs":
			report(RuleLayout, "this includes code from %s, which is not checked because of its name", inclusion.File)
		}
	}
}
