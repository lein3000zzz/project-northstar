// Package manifest reads, writes, and validates northstar.yaml, the file that
// records a project's architecture and the rules its layers must follow.
package manifest

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// FileName is the manifest's name in a project's root directory.
const FileName = "northstar.yaml"

// Schema is the manifest version this build understands.
const Schema = 1

// Any allows everything when used in may_import or external.
const Any = "*"

// Exact ends a confine entry that covers one package but not those below it.
const Exact = "$"

// Guard is how strictly a project enforces its architecture.
type Guard string

// Guard levels, from loosest to strictest.
const (
	GuardNone Guard = "none"
	GuardLint Guard = "lint"
	GuardFull Guard = "full"
)

// Languages lists the languages whose projects this build can check.
func Languages() []string { return []string{"go", "rust", "typescript"} }

// Guards lists every guard level.
func Guards() []string {
	return []string{string(GuardNone), string(GuardLint), string(GuardFull)}
}

// Manifest is the content of northstar.yaml.
type Manifest struct {
	Schema       int               `yaml:"schema"`
	Language     string            `yaml:"language"`
	Architecture string            `yaml:"architecture"`
	Guard        Guard             `yaml:"guard"`
	Templates    string            `yaml:"templates"`
	Options      map[string]string `yaml:"options,omitempty"`
	Layers       map[string]Layer  `yaml:"layers"`
	// Confine maps a package to the only directories that may import it.
	Confine map[string][]string `yaml:"confine,omitempty"`
}

// Layer is one architectural layer and what it may depend on.
type Layer struct {
	// Path is the layer's directory, relative to the project root.
	Path string `yaml:"path"`
	// MayImport names the layers this one may import.
	MayImport []string `yaml:"may_import"`
	// External lists the third-party packages this layer may import.
	External []string `yaml:"external,omitempty"`
	// TestExternal lists those that only its tests may use.
	TestExternal []string `yaml:"test_external,omitempty"`
	// Isolate stops the layer's direct subdirectories from importing each
	// other.
	Isolate bool `yaml:"isolate,omitempty"`
}

var layerName = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)

// Parse decodes and validates a manifest. Unknown fields are errors, so a typo
// in a rule cannot silently disable it.
func Parse(data []byte) (*Manifest, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	var m Manifest
	if err := dec.Decode(&m); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("%s is empty", FileName)
		}
		return nil, fmt.Errorf("parse %s: %w", FileName, err)
	}
	if err := dec.Decode(new(any)); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("parse %s: expected a single YAML document", FileName)
	}
	if err := m.Validate(); err != nil {
		return nil, fmt.Errorf("invalid %s: %w", FileName, err)
	}
	return &m, nil
}

// Validate reports every problem it finds, not only the first.
func (m *Manifest) Validate() error {
	if m.Schema != Schema {
		return fmt.Errorf("schema %d is not supported, this version understands schema %d", m.Schema, Schema)
	}
	var errs []error
	report := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	if m.Language == "" {
		report("language is missing")
	}
	if m.Architecture == "" {
		report("architecture is missing")
	}
	if !slices.Contains(Guards(), string(m.Guard)) {
		report("guard %q is not one of %s", m.Guard, strings.Join(Guards(), ", "))
	}
	if len(m.Layers) == 0 {
		report("layers is empty")
	}

	for i, name := range m.LayerNames() {
		layer := m.Layers[name]
		if !layerName.MatchString(name) {
			report("layers.%s: names use lowercase letters, digits, '-' and '_'", name)
		}
		if err := checkPath(layer.Path); err != nil {
			report("layers.%s.path: %w", name, err)
		}
		for _, other := range m.LayerNames()[:i] {
			if a, b := layer.Path+"/", m.Layers[other].Path+"/"; strings.HasPrefix(a, b) || strings.HasPrefix(b, a) {
				report("layers.%s.path: %s overlaps with layer %s", name, layer.Path, other)
			}
		}
		for _, dep := range layer.MayImport {
			if _, ok := m.Layers[dep]; !ok && dep != Any {
				report("layers.%s.may_import: there is no layer named %q", name, dep)
			}
		}
	}
	for _, pkg := range slices.Sorted(maps.Keys(m.Confine)) {
		if len(m.Confine[pkg]) == 0 {
			report("confine.%s: list at least one directory", pkg)
		}
		for _, dir := range m.Confine[pkg] {
			if err := checkPath(dir); err != nil {
				report("confine.%s: %w", pkg, err)
			}
		}
	}
	return errors.Join(errs...)
}

// LayerNames returns the layer names in sorted order.
func (m *Manifest) LayerNames() []string {
	return slices.Sorted(maps.Keys(m.Layers))
}

// checkPath accepts clean, slash-separated paths below the project root.
func checkPath(p string) error {
	switch {
	case p == "":
		return errors.New("path is missing")
	case p != path.Clean(p), path.IsAbs(p), p == ".", p == "..", strings.HasPrefix(p, "../"),
		strings.ContainsAny(p, `\:*?[]{}!`):
		return fmt.Errorf("%q is not a plain directory path inside the project", p)
	}
	return nil
}

// Load reads the manifest of the project rooted at dir.
func Load(dir string) (*Manifest, error) {
	data, err := os.ReadFile(filepath.Join(dir, FileName)) // #nosec G304 -- reading the user's project is the point
	if err != nil {
		return nil, err
	}
	return Parse(data)
}

// FindRoot returns the closest directory at or above dir that has a manifest.
func FindRoot(dir string) (string, error) {
	start, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	// Without this, a mistyped directory would find the project around it.
	if info, err := os.Stat(start); err != nil {
		return "", err
	} else if !info.IsDir() {
		return "", fmt.Errorf("%s is not a directory", start)
	}
	for current := start; ; current = filepath.Dir(current) {
		if info, err := os.Stat(filepath.Join(current, FileName)); err == nil && info.Mode().IsRegular() {
			return current, nil
		}
		if current == filepath.Dir(current) {
			return "", fmt.Errorf("no %s in %s or any directory above it", FileName, start)
		}
	}
}
