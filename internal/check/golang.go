package check

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/parser"
	"go/scanner"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/mod/modfile"

	"github.com/lein3000zzz/project-northstar/internal/guard"
	"github.com/lein3000zzz/project-northstar/internal/manifest"
)

const (
	goArchLintTool   = "go-arch-lint"
	goArchLintModule = "github.com/fe3dback/go-arch-lint"
)

func checkGo(ctx context.Context, root string, m *manifest.Manifest, run Runner) ([]Violation, error) {
	data, err := os.ReadFile(filepath.Join(root, "go.mod")) // #nosec G304 -- fixed name in the user's project
	if err != nil {
		return nil, err
	}
	module := modfile.ModulePath(data)
	if module == "" {
		return nil, errors.New("go.mod does not declare a module")
	}
	violations, err := scanGoImports(root, module, m)
	if err != nil {
		return nil, err
	}
	if slices.ContainsFunc(violations, func(v Violation) bool { return v.Rule == RuleSyntax }) {
		// The linter gives up on the whole project if it cannot read a file.
		return violations, nil
	}
	linted, err := runGoArchLint(ctx, root, m, run)
	if err != nil {
		return nil, err
	}
	return append(violations, linted...), nil
}

// scanGoImports checks the confine and isolate rules. It reads the imports
// itself because linters skip files with build tags, and code can silence them
// with a comment.
func scanGoImports(root, module string, m *manifest.Manifest) ([]Violation, error) {
	var violations []Violation
	files := token.NewFileSet()
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		file := filepath.ToSlash(rel)
		if entry.IsDir() {
			// The go command never builds these.
			if file != "." && (file == "vendor" || strings.HasPrefix(entry.Name(), ".") || strings.HasPrefix(entry.Name(), "_")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(file, ".go") || !entry.Type().IsRegular() {
			return nil
		}
		source, err := os.ReadFile(path) // #nosec G304 G122 -- reading the user's project is the point
		if err != nil {
			return err
		}
		parsed, err := parser.ParseFile(files, file, source, parser.ImportsOnly)
		if err != nil {
			violations = append(violations, syntaxViolation(file, err))
			return nil
		}
		for _, spec := range parsed.Imports {
			pkg, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return fmt.Errorf("%s: %w", file, err)
			}
			line := files.Position(spec.Pos()).Line
			for _, found := range importViolations(m, module, file, pkg) {
				found.File, found.Line = file, line
				violations = append(violations, found)
			}
		}
		return nil
	})
	return violations, err
}

func syntaxViolation(file string, err error) Violation {
	v := Violation{Rule: RuleSyntax, File: file, Message: err.Error()}
	if list, ok := errors.AsType[scanner.ErrorList](err); ok && len(list) > 0 {
		v.Line, v.Message = list[0].Pos.Line, list[0].Msg
	}
	return v
}

func importViolations(m *manifest.Manifest, module, file, pkg string) []Violation {
	var violations []Violation
	for _, confined := range slices.Sorted(maps.Keys(m.Confine)) {
		dirs := m.Confine[confined]
		if covers(confined, pkg) && !slices.ContainsFunc(dirs, func(dir string) bool { return within(dir, file) }) {
			violations = append(violations, Violation{
				Rule: RuleConfine, Message: fmt.Sprintf("%s may only be imported in %s", pkg, strings.Join(dirs, ", ")),
			})
		}
	}
	target, ok := strings.CutPrefix(pkg, module+"/")
	if !ok {
		return violations
	}
	for _, name := range m.LayerNames() {
		layer := m.Layers[name]
		if !layer.Isolate {
			continue
		}
		from, to := part(layer.Path, filepath.ToSlash(filepath.Dir(file))), part(layer.Path, target)
		if from != "" && to != "" && from != to {
			violations = append(violations, Violation{
				Rule: RuleIsolate, Message: fmt.Sprintf("%s and %s are separate parts of layer %s and may not import each other", from, to, name),
			})
		}
	}
	return violations
}

// covers reports whether a confine entry applies to pkg.
func covers(entry, pkg string) bool {
	if exact, ok := strings.CutSuffix(entry, manifest.Exact); ok {
		return pkg == exact
	}
	return pkg == entry || strings.HasPrefix(pkg, entry+"/")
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

// goArchLintReport is the part of go-arch-lint's JSON output that we use.
type goArchLintReport struct {
	Type    string
	Payload struct {
		ExecutionWarnings []struct{ Text string }
		ArchWarningsDeps  []struct {
			ComponentName      string
			FileRelativePath   string
			ResolvedImportName string
			Reference          struct{ Line int }
		}
		ArchWarningsNotMatched []struct{ FileRelativePath string }
		OmittedCount           int
	}
}

// runGoArchLint checks imports between layers and code outside all layers. The
// rules come from the manifest, so changing the configuration on disk cannot
// hide a violation.
func runGoArchLint(ctx context.Context, root string, m *manifest.Manifest, run Runner) ([]Violation, error) {
	version, ok := m.Tools[goArchLintTool]
	if !ok {
		return nil, fmt.Errorf("%s does not say which version of %s to use under tools", manifest.FileName, goArchLintTool)
	}
	present := existingLayers(root, m)
	if len(present.Layers) == 0 {
		return nil, nil // checkLayers has reported them all
	}
	rules, err := guard.Files(present)
	if err != nil {
		return nil, err
	}
	temp, err := os.MkdirTemp("", "northstar-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(temp) }()
	config := filepath.Join(temp, "go-arch-lint.yml")
	if err := os.WriteFile(config, rules[guard.GoArchLintFile], 0o600); err != nil {
		return nil, err
	}

	out, err := run(ctx, root, "go", "run", goArchLintModule+"@"+version, "check",
		"--project-path", root, "--arch-file", config, "--max-warnings", "1000",
		"--output-type", "json", "--output-json-one-line")
	exit, failed := errors.AsType[*exec.ExitError](err)
	if err != nil && !failed {
		return nil, fmt.Errorf("run %s: %w", goArchLintTool, err)
	}
	var report goArchLintReport
	if jsonErr := json.Unmarshal(out, &report); jsonErr != nil || report.Type != "models.Check" {
		if failed {
			return nil, fmt.Errorf("run %s: %w\n%s%s", goArchLintTool, err, exit.Stderr, out)
		}
		return nil, fmt.Errorf("%s printed something unexpected: %s", goArchLintTool, out)
	}

	var violations []Violation
	for _, w := range report.Payload.ArchWarningsDeps {
		violations = append(violations, Violation{
			Rule: RuleImport, File: strings.TrimPrefix(filepath.ToSlash(w.FileRelativePath), "/"), Line: w.Reference.Line,
			Message: fmt.Sprintf("layer %s may not import %s", w.ComponentName, w.ResolvedImportName),
		})
	}
	for _, w := range report.Payload.ArchWarningsNotMatched {
		violations = append(violations, Violation{
			Rule: RuleLayout, File: strings.TrimPrefix(filepath.ToSlash(w.FileRelativePath), "/"),
			Message: "this file is outside every layer in " + manifest.FileName,
		})
	}
	if n := report.Payload.OmittedCount; n > 0 {
		violations = append(violations, Violation{
			Rule: RuleImport, File: manifest.FileName, Message: fmt.Sprintf("%d more violations are not shown", n),
		})
	}
	if w := report.Payload.ExecutionWarnings; len(w) > 0 {
		return nil, fmt.Errorf("%s could not check the project: %s", goArchLintTool, w[0].Text)
	}
	if failed && len(violations) == 0 {
		return nil, fmt.Errorf("run %s: %w\n%s%s", goArchLintTool, err, exit.Stderr, out)
	}
	return violations, nil
}

// existingLayers returns a copy of the manifest without the layers whose
// directory is missing. The linter would refuse to check the others.
func existingLayers(root string, m *manifest.Manifest) *manifest.Manifest {
	present := *m
	present.Layers = map[string]manifest.Layer{}
	for name, layer := range m.Layers {
		if info, err := os.Stat(filepath.Join(root, filepath.FromSlash(layer.Path))); err == nil && info.IsDir() {
			present.Layers[name] = layer
		}
	}
	for name, layer := range present.Layers {
		layer.MayImport = slices.DeleteFunc(slices.Clone(layer.MayImport), func(dep string) bool {
			_, ok := present.Layers[dep]
			return !ok && dep != manifest.Any
		})
		present.Layers[name] = layer
	}
	return &present
}
