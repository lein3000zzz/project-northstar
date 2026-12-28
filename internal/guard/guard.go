// Package guard turns a manifest's rules into linter configuration.
package guard

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"go.yaml.in/yaml/v3"

	"github.com/lein3000zzz/project-northstar/internal/manifest"
)

// Dir holds the generated configuration inside a project.
const Dir = ".northstar"

// generated lists every file Files can return, for any language.
var generated = []string{GoArchLintFile, GoDepguardFile, DependencyCruiserFile}

const header = "# Generated from " + manifest.FileName + ". Do not edit.\n" +
	"# Change the rules there, then run `northstar sync`.\n"

// Files returns the generated configuration, keyed by slash-separated path.
// Projects with guard "none" have none.
func Files(m *manifest.Manifest) (map[string][]byte, error) {
	if m.Guard == manifest.GuardNone {
		return map[string][]byte{}, nil
	}
	for _, name := range m.LayerNames() {
		if m.Language != "rust" && len(m.Layers[name].TestExternal) > 0 {
			return nil, fmt.Errorf("invalid %s: layers.%s.test_external is only available for Rust", manifest.FileName, name)
		}
	}
	switch m.Language {
	case "go":
		return goFiles(m)
	case "typescript":
		return typeScriptFiles(m)
	case "rust":
		return rustFiles(m)
	default:
		return nil, fmt.Errorf("no guard is available for language %q", m.Language)
	}
}

func encode(v any) ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteString(header)
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Sync makes the generated configuration in the project rooted at dir match
// the manifest, and returns the files it updated and removed.
func Sync(dir string, m *manifest.Manifest) (updated, removed []string, err error) {
	want, err := Files(m)
	if err != nil {
		return nil, nil, err
	}
	// The root keeps a symlinked .northstar from leading outside the project.
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, nil, err
	}
	defer func() { err = errors.Join(err, root.Close()) }()

	for _, file := range generated {
		name := filepath.FromSlash(file)
		content, wanted := want[file]
		if !wanted {
			switch err := root.Remove(name); {
			case err == nil:
				removed = append(removed, file)
			case !errors.Is(err, fs.ErrNotExist):
				return updated, removed, err
			}
			continue
		}
		if got, err := root.ReadFile(name); err == nil && bytes.Equal(got, content) {
			continue
		}
		if err := root.MkdirAll(Dir, 0o755); err != nil {
			return updated, removed, err
		}
		if err := root.WriteFile(name, content, 0o644); err != nil {
			return updated, removed, err
		}
		updated = append(updated, file)
	}
	if len(want) == 0 {
		_ = root.Remove(Dir) // Fails, as it should, if the user keeps files there.
	}
	return updated, removed, nil
}
