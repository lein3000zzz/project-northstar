package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/lein3000zzz/project-northstar/internal/bundle"
	"github.com/lein3000zzz/project-northstar/internal/manifest"
	"github.com/lein3000zzz/project-northstar/internal/scaffold"
	"github.com/lein3000zzz/project-northstar/templates"
)

const allAgents = "all"

type initFlags struct {
	name, module, language, architecture, guard, http string

	agents                   []string
	noExample, docker, noGit bool
	dryRun, json             bool
}

// initResult is what init reports with --json.
type initResult struct {
	Directory    string            `json:"directory"`
	Name         string            `json:"name"`
	Language     string            `json:"language"`
	Architecture string            `json:"architecture"`
	Guard        string            `json:"guard"`
	Options      map[string]string `json:"options"`
	Templates    string            `json:"templates"`
	DryRun       bool              `json:"dry_run"`
	Git          bool              `json:"git"`
	Files        []string          `json:"files"`
}

func newInit() *cobra.Command {
	var flags initFlags
	cmd := &cobra.Command{
		Use:   "init [directory]",
		Short: "Create a project",
		Long: "Create a project in a new or empty directory, the current one by default.\n\n" +
			"The project builds and passes its own checks right away.",
		Example: "  northstar init orders --lang go --arch hexagonal --module github.com/you/orders\n" +
			"  northstar init orders --lang go --arch hexagonal --module github.com/you/orders --agents",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runInit(cmd, args, flags)
		},
	}
	f := cmd.Flags()
	f.StringVarP(&flags.language, "lang", "l", "", "language: go")
	f.StringVarP(&flags.architecture, "arch", "a", "", "architecture: hexagonal")
	f.StringVarP(&flags.name, "name", "n", "", "project name (default: the directory's name)")
	f.StringVarP(&flags.module, "module", "m", "", "Go module path, such as github.com/you/orders")
	f.StringVar(&flags.guard, "guard", string(manifest.GuardFull),
		"enforcement: none, lint (lint rules and CI), or full (adds northstar check)")
	f.StringVar(&flags.http, "http", "", "Go HTTP library: fasthttp or nethttp (default: fasthttp)")
	f.StringSliceVar(&flags.agents, "agents", nil,
		"add rules for coding agents; narrow with --agents=claude,gemini")
	f.Lookup("agents").NoOptDefVal = allAgents
	f.BoolVar(&flags.noExample, "no-example", false, "leave out the example feature")
	f.BoolVar(&flags.docker, "docker", false, "add a Dockerfile")
	f.BoolVar(&flags.noGit, "no-git", false, "do not create a git repository")
	f.BoolVar(&flags.dryRun, "dry-run", false, "list the files without writing them")
	f.BoolVar(&flags.json, "json", false, "print the result as JSON")
	return cmd
}

func runInit(cmd *cobra.Command, args []string, flags initFlags) error {
	dir := "."
	if len(args) == 1 {
		dir = args[0]
	}
	agentRules := cmd.Flags().Changed("agents")
	agents := flags.agents
	if slices.Contains(agents, allAgents) {
		for name := range strings.SplitSeq(dir, ",") {
			// "--agents claude" parses as a bare --agents and a directory.
			if slices.Contains(scaffold.Agents(), name) {
				return fmt.Errorf("use --agents=%s, with an equals sign (or ./%s if that is the directory)", dir, dir)
			}
		}
		if len(agents) > 1 {
			return errors.New("--agents=all already covers every agent, do not combine it with others")
		}
		agents = scaffold.Agents()
	}

	var missing []string
	if flags.language == "" {
		missing = append(missing, "--lang")
	}
	if flags.architecture == "" {
		missing = append(missing, "--arch")
	}
	if len(missing) > 0 {
		return fmt.Errorf("missing %s", strings.Join(missing, " and "))
	}

	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	name := flags.name
	if name == "" {
		name = filepath.Base(abs)
		if err := scaffold.CheckName(name); err != nil {
			return fmt.Errorf("%w (set one with --name)", err)
		}
	}
	options := map[string]string{}
	if flags.http != "" {
		options["http"] = flags.http
	}

	b, err := bundle.Open(templates.FS)
	if err != nil {
		return err
	}
	project, err := scaffold.Generate(b, scaffold.Request{
		Name:         name,
		Module:       flags.module,
		Language:     flags.language,
		Architecture: flags.architecture,
		Guard:        manifest.Guard(flags.guard),
		Options:      options,
		AgentRules:   agentRules,
		Agents:       agents,
		Example:      !flags.noExample,
		Docker:       flags.docker,
		Northstar:    pinnedVersion(buildVersion()),
	})
	if err != nil {
		return err
	}

	result := initResult{
		Directory:    abs,
		Name:         name,
		Language:     project.Manifest.Language,
		Architecture: project.Manifest.Architecture,
		Guard:        string(project.Manifest.Guard),
		Options:      project.Manifest.Options,
		Templates:    project.Manifest.Templates,
		DryRun:       flags.dryRun,
		Files:        project.Paths(),
	}
	if flags.dryRun {
		if err := scaffold.CheckTarget(abs); err != nil {
			return err
		}
		return report(cmd.OutOrStdout(), result, flags.json, dir)
	}
	if err := project.Write(abs); err != nil {
		return err
	}
	if !flags.noGit {
		result.Git, err = gitInit(cmd, abs)
		if err != nil {
			// The project itself is complete, so this is not a failure.
			_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "warning: no git repository was created:", err)
		}
	}
	return report(cmd.OutOrStdout(), result, flags.json, dir)
}

func report(w io.Writer, result initResult, asJSON bool, dir string) error {
	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(result)
	}
	var out strings.Builder
	if result.DryRun {
		fmt.Fprintf(&out, "Would create %d files in %s:\n", len(result.Files), result.Directory)
		for _, file := range result.Files {
			fmt.Fprintf(&out, "  %s\n", file)
		}
	} else {
		fmt.Fprintf(&out, "Created %s (%s, %s) in %s\n\nNext:\n",
			result.Name, result.Language, result.Architecture, result.Directory)
		if dir != "." {
			if strings.ContainsAny(dir, " \t'\"$&;()") {
				dir = strconv.Quote(dir)
			}
			fmt.Fprintf(&out, "  cd %s\n", dir)
		}
		out.WriteString("  make test\n  make run\n")
	}
	_, err := io.WriteString(w, out.String())
	return err
}

// gitInit creates a repository in dir unless it is already inside one.
func gitInit(cmd *cobra.Command, dir string) (bool, error) {
	git, err := exec.LookPath("git")
	if err != nil {
		return false, errors.New("git is not installed")
	}
	inside := exec.CommandContext(cmd.Context(), git, "rev-parse", "--is-inside-work-tree") // #nosec G204 -- fixed arguments
	inside.Dir = dir
	if inside.Run() == nil {
		return false, nil
	}
	create := exec.CommandContext(cmd.Context(), git, "init", "--quiet", "--initial-branch=main") // #nosec G204 -- fixed arguments
	create.Dir = dir
	create.Env = os.Environ()
	if out, err := create.CombinedOutput(); err != nil {
		return false, fmt.Errorf("git init: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return true, nil
}

var releaseVersion = regexp.MustCompile(`^v?(\d+\.\d+\.\d+)$`)

// pinnedVersion returns the version generated projects should run. Builds that
// are not releases cannot be downloaded by version, so they use the newest.
func pinnedVersion(version string) string {
	if match := releaseVersion.FindStringSubmatch(version); match != nil {
		return "v" + match[1]
	}
	return "latest"
}
