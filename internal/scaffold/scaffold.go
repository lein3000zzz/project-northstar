// Package scaffold generates new projects.
package scaffold

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/mod/module"

	"github.com/lein3000zzz/project-northstar/internal/bundle"
	"github.com/lein3000zzz/project-northstar/internal/guard"
	"github.com/lein3000zzz/project-northstar/internal/manifest"
)

// Agent tools that need a file besides AGENTS.md.
const (
	AgentClaude = "claude"
	AgentGemini = "gemini"
)

// Agents lists the values --agents accepts besides "all".
func Agents() []string { return []string{AgentClaude, AgentGemini} }

// Request describes the project to generate.
type Request struct {
	Name         string
	Module       string
	Language     string
	Architecture string
	Guard        manifest.Guard
	Options      map[string]string
	// AgentRules adds AGENTS.md files; Agents adds what each named tool needs
	// in order to read them.
	AgentRules bool
	Agents     []string
	Example    bool
	Docker     bool
	// Northstar is the tool version the project's own checks should run.
	Northstar string
}

// Project is a generated project that has not been written yet.
type Project struct {
	Manifest *manifest.Manifest
	Files    map[string][]byte
}

// Paths returns the project's files in sorted order.
func (p *Project) Paths() []string { return slices.Sorted(maps.Keys(p.Files)) }

const agentsFile = "AGENTS.md"

var (
	projectName = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)
	// reservedName matches names that mean something else as a directory or
	// binary, to Go or to Windows.
	reservedName = regexp.MustCompile(`^(internal|main|test|testdata|vendor|con|prn|aux|nul|com\d|lpt\d)$`)
)

// CheckName reports whether name works as a project name in every language.
func CheckName(name string) error {
	if !projectName.MatchString(name) || len(name) > 64 {
		return fmt.Errorf("project name %q must be lowercase words joined by hyphens, starting with a letter", name)
	}
	if reservedName.MatchString(name) {
		return fmt.Errorf("project name %q is reserved, choose another", name)
	}
	return nil
}

// CheckModule reports whether path works as a Go module path.
func CheckModule(modulePath string) error {
	if modulePath == "" {
		return errors.New("a Go project needs a module path, for example --module github.com/you/orders")
	}
	if err := module.CheckPath(modulePath); err != nil {
		return fmt.Errorf("invalid module path: %w", err)
	}
	if slices.Contains(strings.Split(modulePath, "/"), "vendor") {
		return fmt.Errorf("invalid module path %q: Go gives \"vendor\" a special meaning", modulePath)
	}
	return nil
}

// CheckGuard reports whether guard is a known level.
func CheckGuard(guard string) error {
	if !slices.Contains(manifest.Guards(), guard) {
		return fmt.Errorf("unknown guard %q, choose one of: %s", guard, strings.Join(manifest.Guards(), ", "))
	}
	return nil
}

// CheckAgents reports whether every agent is known.
func CheckAgents(agents []string) error {
	for _, name := range agents {
		if !slices.Contains(Agents(), name) {
			return fmt.Errorf("unknown agent %q, choose from: %s", name, strings.Join(Agents(), ", "))
		}
	}
	return nil
}

// Generate renders the requested project in memory.
func Generate(b *bundle.Bundle, req Request) (*Project, error) {
	if err := CheckName(req.Name); err != nil {
		return nil, err
	}
	lang, err := b.Catalog.Language(req.Language)
	if err != nil {
		return nil, err
	}
	if err := lang.CheckArchitecture(req.Architecture); err != nil {
		return nil, err
	}
	options, err := lang.ResolveOptions(req.Options)
	if err != nil {
		return nil, err
	}
	if err := CheckGuard(string(req.Guard)); err != nil {
		return nil, err
	}
	if err := CheckAgents(req.Agents); err != nil {
		return nil, err
	}
	if req.Language == "rust" && slices.Contains([]string{"build", "deps", "examples", "incremental"}, req.Name) {
		return nil, fmt.Errorf("project name %q is reserved by Cargo, choose another", req.Name)
	}
	if req.Language == "go" {
		if err := CheckModule(req.Module); err != nil {
			return nil, err
		}
	} else if req.Module != "" {
		return nil, fmt.Errorf("--module is not available for %s", lang.Title)
	}

	files, err := b.Render(req.Language, bundle.Data{
		Name:         req.Name,
		Module:       req.Module,
		Architecture: req.Architecture,
		Guard:        string(req.Guard),
		Options:      options,
		Example:      req.Example,
		Docker:       req.Docker,
		Templates:    b.Catalog.Version,
		Northstar:    req.Northstar,
	})
	if err != nil {
		return nil, fmt.Errorf("templates %s: %w", b.Catalog.Version, err)
	}
	applyAgents(files, req)
	m, err := manifest.Parse(files[manifest.FileName])
	if err != nil {
		return nil, fmt.Errorf("templates %s: %w", b.Catalog.Version, err)
	}
	if m.Language != req.Language || m.Architecture != req.Architecture || m.Guard != req.Guard ||
		!maps.Equal(m.Options, options) {
		return nil, fmt.Errorf("templates %s: the manifest does not match the request", b.Catalog.Version)
	}
	guards, err := guard.Files(m)
	if err != nil {
		return nil, fmt.Errorf("templates %s: %w", b.Catalog.Version, err)
	}
	maps.Copy(files, guards)
	if req.Language == "rust" {
		if err := finishCargoLock(files, req.Name); err != nil {
			return nil, err
		}
	}
	if err := bundle.CheckClashes(files); err != nil {
		return nil, fmt.Errorf("templates %s: %w", b.Catalog.Version, err)
	}
	return &Project{Manifest: m, Files: files}, nil
}

// applyAgents drops the agent rules unless requested, and otherwise adds the
// files that make each selected tool read them.
func applyAgents(files map[string][]byte, req Request) {
	for _, file := range slices.Collect(maps.Keys(files)) {
		if path.Base(file) != agentsFile {
			continue
		}
		switch {
		case !req.AgentRules:
			delete(files, file)
		case slices.Contains(req.Agents, AgentClaude):
			// A CLAUDE.md anywhere turns off the native AGENTS.md lookup, so
			// every AGENTS.md needs its own import.
			files[path.Join(path.Dir(file), "CLAUDE.md")] = []byte("@" + agentsFile + "\n")
		}
	}
	if req.AgentRules && slices.Contains(req.Agents, AgentGemini) {
		files[".gemini/settings.json"] = []byte("{\n  \"context\": {\n    \"fileName\": [\"AGENTS.md\", \"GEMINI.md\"]\n  }\n}\n")
	}
}

// CheckTarget reports whether a project can be written to dir: it must not
// exist yet, or be empty apart from a .git directory.
func CheckTarget(dir string) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Name() != ".git" {
			return fmt.Errorf("%s is not empty (found %s), choose an empty or new directory", dir, entry.Name())
		}
	}
	return nil
}

// Write creates the project in dir. It never overwrites a file, and removes
// what it created if it cannot finish.
func (p *Project) Write(dir string) (err error) {
	if err := CheckTarget(dir); err != nil {
		return err
	}
	parents, err := makeParents(dir)
	defer func() {
		if err != nil {
			for _, name := range slices.Backward(parents) {
				_ = os.Remove(name)
			}
		}
	}()
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, root.Close()) }()

	var created []string
	defer func() {
		if err == nil {
			return
		}
		for _, name := range slices.Backward(created) {
			_ = root.Remove(name)
		}
	}()
	for _, file := range p.Paths() {
		dirs, err := makeDirs(root, path.Dir(file))
		created = append(created, dirs...)
		if err != nil {
			return err
		}
		name := filepath.FromSlash(file)
		f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			return err
		}
		created = append(created, name)
		_, err = f.Write(p.Files[file])
		if err := errors.Join(err, f.Close()); err != nil {
			return fmt.Errorf("write %s: %w", file, err)
		}
	}
	return nil
}

// makeParents creates dir and its missing parents, returning those it created.
func makeParents(dir string) ([]string, error) {
	if info, err := os.Stat(dir); err == nil && info.IsDir() {
		return nil, nil
	}
	var created []string
	if parent := filepath.Dir(dir); parent != dir {
		var err error
		if created, err = makeParents(parent); err != nil {
			return created, err
		}
	}
	if err := os.Mkdir(dir, 0o755); err != nil { // #nosec G301 -- a project directory is not secret
		return created, err
	}
	return append(created, dir), nil
}

// makeDirs creates dir and its missing parents, returning those it created.
func makeDirs(root *os.Root, dir string) ([]string, error) {
	if dir == "." {
		return nil, nil
	}
	created, err := makeDirs(root, path.Dir(dir))
	if err != nil {
		return created, err
	}
	name := filepath.FromSlash(dir)
	switch err := root.Mkdir(name, 0o755); {
	case err == nil:
		return append(created, name), nil
	case errors.Is(err, fs.ErrExist):
		return created, nil
	default:
		return created, err
	}
}

// finishCargoLock puts the packages in Cargo.lock in order, which depends on the
// project's name. Cargo refuses a file that it would write differently.
func finishCargoLock(files map[string][]byte, name string) error {
	const start = "[[package]]\n"
	header, rest, ok := strings.Cut(string(files["Cargo.lock"]), start)
	if !ok {
		return nil
	}
	packages := strings.Split(strings.TrimSpace(rest), "\n\n"+start)
	nameOf := func(entry string) string {
		line, _, _ := strings.Cut(entry, "\n")
		return strings.Trim(strings.TrimPrefix(line, "name = "), `"`)
	}
	taken := 0
	for _, entry := range packages {
		if nameOf(entry) == name {
			taken++
		}
	}
	if taken > 1 {
		return fmt.Errorf("project name %q is the name of a crate it uses, choose another", name)
	}
	slices.SortStableFunc(packages, func(a, b string) int { return strings.Compare(nameOf(a), nameOf(b)) })
	files["Cargo.lock"] = []byte(header + start + strings.Join(packages, "\n\n"+start) + "\n")
	return nil
}
