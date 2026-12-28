package guard

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"golang.org/x/mod/module"

	"github.com/lein3000zzz/project-northstar/internal/manifest"
)

// Paths of the configuration generated for Go projects.
const (
	GoArchLintFile = Dir + "/go-arch-lint.yml"
	GoDepguardFile = Dir + "/golangci.yml"
)

type archFile struct {
	Version    int                      `yaml:"version"`
	Workdir    string                   `yaml:"workdir"`
	Exclude    []string                 `yaml:"exclude"`
	Allow      archAllow                `yaml:"allow"`
	Vendors    map[string]archComponent `yaml:"vendors,omitempty"`
	Components map[string]archComponent `yaml:"components"`
	Deps       map[string]archDeps      `yaml:"deps"`
}

type archAllow struct {
	DepOnAnyVendor bool `yaml:"depOnAnyVendor"`
	// DeepScan also follows constructor arguments, which reports ordinary
	// dependency injection as a violation. Import rules are what we want.
	DeepScan bool `yaml:"deepScan"`
}

type archComponent struct {
	In []string `yaml:"in"`
}

type archDeps struct {
	AnyProjectDeps bool     `yaml:"anyProjectDeps,omitempty"`
	AnyVendorDeps  bool     `yaml:"anyVendorDeps,omitempty"`
	MayDependOn    []string `yaml:"mayDependOn,omitempty"`
	CanUse         []string `yaml:"canUse,omitempty"`
}

func goFiles(m *manifest.Manifest) (map[string][]byte, error) {
	if err := validateGoPackages(m); err != nil {
		return nil, fmt.Errorf("invalid %s: %w", manifest.FileName, err)
	}
	arch, err := encode(goArchLint(m))
	if err != nil {
		return nil, fmt.Errorf("encode %s: %w", GoArchLintFile, err)
	}
	depguard, err := encode(goDepguard(m))
	if err != nil {
		return nil, fmt.Errorf("encode %s: %w", GoDepguardFile, err)
	}
	return map[string][]byte{GoArchLintFile: arch, GoDepguardFile: depguard}, nil
}

func goArchLint(m *manifest.Manifest) archFile {
	file := archFile{
		Version:    3,
		Workdir:    ".",
		Exclude:    []string{"vendor"},
		Vendors:    map[string]archComponent{},
		Components: map[string]archComponent{},
		Deps:       map[string]archDeps{},
	}
	for _, name := range m.LayerNames() {
		layer := m.Layers[name]
		file.Components[name] = archComponent{In: []string{layer.Path, layer.Path + "/**"}}

		deps := archDeps{
			AnyProjectDeps: slices.Contains(layer.MayImport, manifest.Any),
			AnyVendorDeps:  slices.Contains(layer.External, manifest.Any),
		}
		if !deps.AnyProjectDeps {
			// A layer spans several packages, and external tests import the
			// package they test, so a layer may always import itself.
			deps.MayDependOn = append([]string{name}, layer.MayImport...)
			slices.Sort(deps.MayDependOn)
			deps.MayDependOn = slices.Compact(deps.MayDependOn)
		}
		if !deps.AnyVendorDeps {
			for _, pkg := range slices.Sorted(slices.Values(layer.External)) {
				file.Vendors[pkg] = archComponent{In: []string{pkg, pkg + "/**"}}
				deps.CanUse = append(deps.CanUse, pkg)
			}
		}
		file.Deps[name] = deps
	}
	return file
}

type golangciFile struct {
	Version string `yaml:"version"`
	Run     struct {
		RelativePathMode string `yaml:"relative-path-mode"`
	} `yaml:"run"`
	Linters struct {
		Default    string   `yaml:"default"`
		Enable     []string `yaml:"enable,omitempty"`
		Exclusions struct {
			Generated string `yaml:"generated"`
		} `yaml:"exclusions"`
		Settings struct {
			Depguard struct {
				Rules map[string]depguardRule `yaml:"rules,omitempty"`
			} `yaml:"depguard"`
		} `yaml:"settings"`
	} `yaml:"linters"`
}

type depguardRule struct {
	Files []string       `yaml:"files"`
	Deny  []depguardDeny `yaml:"deny"`
}

type depguardDeny struct {
	Pkg  string `yaml:"pkg"`
	Desc string `yaml:"desc"`
}

func goDepguard(m *manifest.Manifest) golangciFile {
	var file golangciFile
	file.Version = "2"
	file.Run.RelativePathMode = "gomod"
	file.Linters.Default = "none"
	file.Linters.Exclusions.Generated = "disable"
	file.Linters.Enable = []string{"depguard"}
	rules := map[string]depguardRule{}
	if len(m.Confine) == 0 {
		// golangci-lint refuses to run without a rule, so give it one that
		// can never match.
		rules["none"] = depguardRule{
			Files: []string{"$all"},
			Deny:  []depguardDeny{{Pkg: "northstar.invalid", Desc: "placeholder"}},
		}
	}
	for i, pkg := range slices.Sorted(maps.Keys(m.Confine)) {
		dirs := m.Confine[pkg]
		files := []string{"$all"}
		for _, dir := range dirs {
			// Without the base path, internal/domain/<dir>/ would match too.
			files = append(files, "!${base-path}/"+dir+"/**")
		}
		// golangci-lint splits keys at dots, so a package path cannot be one.
		rules[fmt.Sprintf("confine-%d", i+1)] = depguardRule{
			Files: files,
			Deny:  denyPackage(pkg, "only allowed in "+strings.Join(dirs, ", ")),
		}
	}
	file.Linters.Settings.Depguard.Rules = rules
	return file
}

// denyPackage denies pkg and the packages below it, or only pkg itself if it
// ends in "$". depguard matches bare names by prefix, which would also deny
// unrelated packages such as pkg-extra.
func denyPackage(pkg, desc string) []depguardDeny {
	if strings.HasSuffix(pkg, manifest.Exact) {
		return []depguardDeny{{Pkg: pkg, Desc: desc}}
	}
	return []depguardDeny{{Pkg: pkg + "$", Desc: desc}, {Pkg: pkg + "/", Desc: desc}}
}

// validateGoPackages rejects package names that could never match an import, or
// that the linters would read as a pattern.
func validateGoPackages(m *manifest.Manifest) error {
	var errs []error
	for _, name := range m.LayerNames() {
		for _, pkg := range m.Layers[name].External {
			if pkg == manifest.Any {
				continue
			}
			if err := module.CheckImportPath(pkg); err != nil {
				errs = append(errs, fmt.Errorf("layers.%s.external: %w", name, err))
			}
		}
	}
	for _, pkg := range slices.Sorted(maps.Keys(m.Confine)) {
		if err := module.CheckImportPath(strings.TrimSuffix(pkg, manifest.Exact)); err != nil {
			errs = append(errs, fmt.Errorf("confine: %w", err))
		}
	}
	return errors.Join(errs...)
}
