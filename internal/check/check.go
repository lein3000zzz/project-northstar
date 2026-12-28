// Package check verifies that a project still follows its architecture.
package check

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/lein3000zzz/project-northstar/internal/guard"
	"github.com/lein3000zzz/project-northstar/internal/manifest"
)

// Rules that a violation can break.
const (
	RuleConfig  = "config"  // generated configuration differs from the manifest
	RuleLayout  = "layout"  // a layer is missing, or code lives outside all layers
	RuleImport  = "import"  // a layer imports something it may not
	RuleConfine = "confine" // a package is imported outside its directories
	RuleIsolate = "isolate" // parts of an isolated layer import each other
	RuleSyntax  = "syntax"  // a file cannot be read, so its imports are unknown
)

// Violation is one broken rule.
type Violation struct {
	Rule    string `json:"rule"`
	File    string `json:"file"`
	Line    int    `json:"line,omitempty"`
	Message string `json:"message"`
}

// Run checks the project rooted at root. An error means the check could not be
// completed, which says nothing about the project.
func Run(ctx context.Context, root string, m *manifest.Manifest) ([]Violation, error) {
	if m.Guard == manifest.GuardNone {
		return nil, fmt.Errorf("%s sets guard to none, so there is nothing to check; set it to full and run northstar sync", manifest.FileName)
	}
	// Walking a directory through a symlink finds nothing.
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, err
	}
	var found []Violation
	switch m.Language {
	case "go":
		found, err = checkGo(ctx, root, m)
		if err != nil {
			return nil, err
		}
	case "typescript":
		found, err = checkTypeScript(root, m)
		if err != nil {
			return nil, err
		}
	case "rust":
		found, err = checkRust(ctx, root, m)
		if err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("this version cannot check %q projects", m.Language)
	}
	config, err := checkConfig(root, m)
	if err != nil {
		return nil, err
	}
	layers, err := checkLayers(root, m)
	if err != nil {
		return nil, err
	}
	violations := slices.Concat(config, layers, found)
	slices.SortFunc(violations, func(a, b Violation) int {
		return cmp.Or(cmp.Compare(a.File, b.File), cmp.Compare(a.Line, b.Line),
			cmp.Compare(a.Rule, b.Rule), cmp.Compare(a.Message, b.Message))
	})
	return slices.Compact(violations), nil
}

// checkConfig reports generated files that are not what the manifest produces.
func checkConfig(root string, m *manifest.Manifest) ([]Violation, error) {
	want, err := guard.Files(m)
	if err != nil {
		return nil, err
	}
	var violations []Violation
	for _, file := range slices.Sorted(maps.Keys(want)) {
		got, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(file))) // #nosec G304 -- fixed names in the user's project
		message := ""
		switch {
		case errors.Is(err, fs.ErrNotExist):
			message = "is missing"
		case err != nil:
			return nil, err
		case !bytes.Equal(normalize(got), normalize(want[file])):
			message = "does not match " + manifest.FileName
		default:
			continue
		}
		violations = append(violations, Violation{
			Rule: RuleConfig, File: file, Message: message + ", run northstar sync to restore it",
		})
	}
	return violations, nil
}

// normalize ignores line endings, which git may convert on checkout.
func normalize(data []byte) []byte {
	return bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
}

// checkLayers reports layers that are missing or reached through a link.
func checkLayers(root string, m *manifest.Manifest) ([]Violation, error) {
	var violations []Violation
	for _, name := range m.LayerNames() {
		dir := m.Layers[name].Path
		problem, err := inspectDir(root, dir)
		if err != nil {
			return nil, err
		}
		if problem != "" {
			violations = append(violations, Violation{
				Rule: RuleLayout, File: dir, Message: "the directory of layer " + name + " " + problem,
			})
		}
	}
	return violations, nil
}

func inspectDir(root, dir string) (problem string, err error) {
	current := root
	for element := range strings.SplitSeq(dir, "/") {
		current = filepath.Join(current, element)
		info, err := os.Lstat(current)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return "is missing", nil
		case err != nil:
			return "", err
		case info.Mode()&(fs.ModeSymlink|fs.ModeIrregular) != 0:
			return "is a link, which hides its code from this check", nil
		case !info.IsDir():
			return "is not a directory", nil
		}
	}
	return "", nil
}
