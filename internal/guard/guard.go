// Package guard turns a manifest's rules into linter configuration.
package guard

import (
	"bytes"
	"fmt"

	"go.yaml.in/yaml/v3"

	"github.com/lein3000zzz/project-northstar/internal/manifest"
)

// Dir holds the generated configuration inside a project.
const Dir = ".northstar"

const header = "# Generated from " + manifest.FileName + ". Do not edit.\n" +
	"# Change the rules there, then run `northstar sync`.\n"

// Files returns the generated configuration, keyed by slash-separated path.
// Projects with guard "none" have none.
func Files(m *manifest.Manifest) (map[string][]byte, error) {
	if m.Guard == manifest.GuardNone {
		return map[string][]byte{}, nil
	}
	switch m.Language {
	case "go":
		return goFiles(m)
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
