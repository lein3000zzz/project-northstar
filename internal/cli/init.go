package cli

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/lein3000zzz/lein3000-ui-cli-go/lein"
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

	offline         bool
	templateVersion string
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

func newInit(env environment) *cobra.Command {
	var flags initFlags
	cmd := &cobra.Command{
		Use:   "init [directory]",
		Short: "Create a project",
		Long: "Create a project in a new or empty directory, the current one by default.\n\n" +
			"The project builds and passes its own checks right away. In a terminal, init asks\n" +
			"for the language, architecture, or module path if you leave one out.\n\n" +
			"It uses the newest published templates that this version understands, or the\n" +
			"built-in ones if there are none or they cannot be reached.",
		Example: "  northstar init orders --lang go --arch hexagonal --module github.com/you/orders\n" +
			"  northstar init orders --lang typescript --arch hexagonal --agents",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runInit(cmd, env, args, flags)
		},
	}
	f := cmd.Flags()
	f.StringVarP(&flags.language, "lang", "l", "", "language: "+strings.Join(manifest.Languages(), " or "))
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
	f.BoolVar(&flags.offline, "offline", false, "use the built-in templates")
	f.StringVar(&flags.templateVersion, "template-version", "", "use exactly this version of the templates")
	f.BoolVar(&flags.dryRun, "dry-run", false, "list the files without writing them")
	f.BoolVar(&flags.json, "json", false, "print the result as JSON")
	return cmd
}

func runInit(cmd *cobra.Command, env environment, args []string, flags initFlags) error {
	set := cmd.Flags().Changed
	a := answers{
		name: flags.name, language: flags.language, architecture: flags.architecture, module: flags.module,
		guard: flags.guard, options: map[string]string{}, agentRules: set("agents"),
	}
	if len(args) == 1 {
		a.dir = args[0]
	}
	if flags.http != "" {
		a.options["http"] = flags.http
	}
	pinned := strings.TrimPrefix(flags.templateVersion, "v")
	if set("template-version") && pinned == "" {
		return errors.New("--template-version is empty")
	}
	var err error
	if a.agents, err = parseAgents(flags.agents, a.dir); err != nil {
		return err
	}
	missing := a.missing()
	ask := len(missing) > 0 && env.asker != nil && !flags.json
	if len(missing) > 0 && !ask {
		return fmt.Errorf("missing %s", strings.Join(missing, " and "))
	}
	if !ask && a.dir == "" {
		a.dir = "."
	}

	// Report bad flags before any download or question.
	if err := a.check(); err != nil {
		return err
	}
	b, reason, err := env.loadTemplates(cmd.Context(), pinned, flags.offline, flags.json)
	if err != nil {
		return err
	}
	if reason != nil {
		env.ui.Notice("Using the built-in templates "+b.Catalog.Version, "Could not get newer ones: "+reason.Error())
	}
	if ask {
		if err := a.checkCatalog(b.Catalog); err != nil {
			builtIn := fallback(b, pinned)
			if builtIn == nil || a.checkCatalog(builtIn.Catalog) != nil {
				return err
			}
			noteFallback(env.ui, b, builtIn, err)
			b = builtIn
		}
		if err := a.complete(cmd.Context(), env.asker, b.Catalog, set); err != nil {
			return err
		}
	}
	abs, name, err := target(a.dir, a.name)
	if err != nil {
		return err
	}
	request := scaffold.Request{
		Name:         name,
		Module:       a.module,
		Language:     a.language,
		Architecture: a.architecture,
		Guard:        manifest.Guard(a.guard),
		Options:      a.options,
		AgentRules:   a.agentRules,
		Agents:       a.agents,
		Example:      !flags.noExample,
		Docker:       flags.docker,
		Northstar:    pinnedVersion(buildVersion()),
	}
	project, err := scaffold.Generate(b, request)
	if err != nil {
		builtIn := fallback(b, pinned)
		if builtIn == nil {
			return err
		}
		other, fallbackErr := scaffold.Generate(builtIn, request)
		if fallbackErr != nil {
			return err // so the request is at fault, not the templates
		}
		noteFallback(env.ui, b, builtIn, err)
		project = other
	}
	if cmd.Context().Err() != nil {
		return lein.ErrCancelled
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
		return env.report(result, flags.json, a.dir)
	}
	if err := project.Write(abs); err != nil {
		return err
	}
	if !flags.noGit {
		result.Git, err = gitInit(cmd, abs)
		if err != nil {
			// The project itself is complete, so this is not a failure.
			env.ui.Notice("No git repository was created", err.Error())
			if cmd.Context().Err() != nil {
				return lein.ErrCancelled
			}
		}
	}
	return env.report(result, flags.json, a.dir)
}

// parseAgents expands "all" and catches a mistake that would otherwise create a
// directory named after an agent.
func parseAgents(agents []string, dir string) ([]string, error) {
	if !slices.Contains(agents, allAgents) {
		return agents, nil
	}
	for name := range strings.SplitSeq(dir, ",") {
		// "--agents claude" parses as a bare --agents and a directory.
		if slices.Contains(scaffold.Agents(), name) {
			return nil, fmt.Errorf("use --agents=%s, with an equals sign (or ./%s if that is the directory)", dir, dir)
		}
	}
	if len(agents) > 1 {
		return nil, errors.New("--agents=all already covers every agent, do not combine it with others")
	}
	return scaffold.Agents(), nil
}

// missing lists the flags for required values that have no default.
func (a answers) missing() []string {
	var flags []string
	if a.language == "" {
		flags = append(flags, "--lang")
	}
	if a.architecture == "" {
		flags = append(flags, "--arch")
	}
	if a.module == "" && (a.language == "" || a.language == "go") {
		flags = append(flags, "--module")
	}
	return flags
}

// check validates what was given without needing the templates.
func (a answers) check() error {
	if a.name != "" {
		if err := scaffold.CheckName(a.name); err != nil {
			return err
		}
	}
	if a.module != "" && a.language == "go" {
		if err := scaffold.CheckModule(a.module); err != nil {
			return err
		}
	}
	if err := scaffold.CheckGuard(a.guard); err != nil {
		return err
	}
	if err := scaffold.CheckAgents(a.agents); err != nil {
		return err
	}
	if a.dir != "" {
		_, _, err := target(a.dir, a.name)
		return err
	}
	return nil
}

// checkCatalog validates what was given against the templates.
func (a answers) checkCatalog(catalog bundle.Catalog) error {
	if a.language == "" {
		return nil
	}
	lang, err := catalog.Language(a.language)
	if err != nil {
		return err
	}
	if a.architecture != "" {
		if err := lang.CheckArchitecture(a.architecture); err != nil {
			return err
		}
	}
	_, err = lang.ResolveOptions(a.options)
	return err
}

// target resolves the project's directory and name, and checks that both can
// be used.
func target(dir, name string) (abs, projectName string, err error) {
	abs, err = filepath.Abs(dir)
	if err != nil {
		return "", "", err
	}
	if name == "" {
		name = filepath.Base(abs)
		if err := scaffold.CheckName(name); err != nil {
			return "", "", fmt.Errorf("%w (set one with --name)", err)
		}
	}
	return abs, name, scaffold.CheckTarget(abs)
}

// fallback returns the built-in templates if they may replace b, which newer
// templates that turn out not to work must not prevent. Otherwise it returns nil.
func fallback(b *bundle.Bundle, pinned string) *bundle.Bundle {
	if pinned != "" {
		return nil
	}
	builtIn, err := bundle.Open(templates.FS)
	if err != nil || builtIn.Catalog.Version == b.Catalog.Version {
		return nil
	}
	return builtIn
}

func noteFallback(ui *lein.Printer, b, builtIn *bundle.Bundle, reason error) {
	ui.Notice("Using the built-in templates "+builtIn.Catalog.Version,
		"Templates "+b.Catalog.Version+" do not work here: "+reason.Error())
}

var shellSafe = regexp.MustCompile(`^[A-Za-z0-9_./~:\\-]+$`)

func shellQuote(s string) string {
	if shellSafe.MatchString(s) {
		return s
	}
	if quoted := visible(s); quoted != s {
		return "$'" + strings.ReplaceAll(quoted[1:len(quoted)-1], "'", `\'`) + "'"
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func (env environment) report(result initResult, asJSON bool, dir string) error {
	if asJSON {
		return writeJSON(env.stdout, result)
	}
	if result.DryRun {
		env.ui.Printf("Would create %d files in %s\n\n", len(result.Files), result.Directory)
		env.ui.Tree(filepath.Base(result.Directory), result.Files...)
		return nil
	}
	env.ui.Printf("Created %s (%s, %s) in %s\n\nNext:\n",
		result.Name, result.Language, result.Architecture, result.Directory)
	next := []string{"make test", "make run"}
	if dir != "." {
		next = append([]string{"cd " + shellQuote(dir)}, next...)
	}
	env.ui.Code(next...)
	return nil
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
