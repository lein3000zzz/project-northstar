package cli

import (
	"context"
	"errors"
	"io"
	"maps"
	"path/filepath"
	"slices"

	"charm.land/huh/v2"

	"github.com/lein3000zzz/project-northstar/internal/bundle"
	"github.com/lein3000zzz/project-northstar/internal/manifest"
	"github.com/lein3000zzz/project-northstar/internal/scaffold"
)

// answers are the choices init needs, from flags or prompts.
type answers struct {
	dir, language, architecture, module string
	guard                               manifest.Guard
	options                             map[string]string
	agentRules                          bool
	agents                              []string
}

// prompter asks for whatever the flags left open.
type prompter struct {
	in  io.Reader
	out io.Writer
	// accessible replaces the interactive forms with plain questions.
	accessible bool
	// isSet reports whether a flag was given, so it is not asked about.
	isSet func(flag string) bool
}

func (p prompter) ask(ctx context.Context, catalog bundle.Catalog, a *answers) error {
	var fields []huh.Field
	if a.dir == "" {
		fields = append(fields, huh.NewInput().Title("Directory").Description("Its name becomes the project's name.").
			Placeholder("orders").Value(&a.dir).Validate(p.checkDir))
	}
	if a.language == "" {
		var choices []huh.Option[string]
		for _, name := range slices.Sorted(maps.Keys(catalog.Languages)) {
			choices = append(choices, huh.NewOption(catalog.Languages[name].Title, name))
		}
		fields = append(fields, huh.NewSelect[string]().Title("Language").Options(choices...).Value(&a.language))
	}
	if err := p.run(ctx, fields); err != nil {
		return err
	}

	lang, err := catalog.Language(a.language)
	if err != nil {
		return err
	}
	fields = nil
	if a.architecture == "" {
		var choices []huh.Option[string]
		for _, name := range slices.Sorted(maps.Keys(lang.Architectures)) {
			choices = append(choices, huh.NewOption(name+": "+lang.Architectures[name], name))
		}
		fields = append(fields, huh.NewSelect[string]().Title("Architecture").Options(choices...).Value(&a.architecture))
	}
	if a.language == "go" && a.module == "" {
		fields = append(fields, huh.NewInput().Title("Go module path").Placeholder("github.com/you/orders").
			Value(&a.module).Validate(scaffold.CheckModule))
	}
	chosen := map[string]*string{}
	for _, name := range slices.Sorted(maps.Keys(lang.Options)) {
		if p.isSet(name) {
			continue
		}
		option := lang.Options[name]
		value := option.Default
		chosen[name] = &value
		fields = append(fields, huh.NewSelect[string]().Title(option.Title).Options(huh.NewOptions(option.Values...)...).Value(&value))
	}
	if !p.isSet("guard") {
		fields = append(fields, huh.NewSelect[manifest.Guard]().Title("How strictly should the architecture be enforced?").Options(
			huh.NewOption("full: lint rules, CI, and northstar check", manifest.GuardFull),
			huh.NewOption("lint: lint rules and CI", manifest.GuardLint),
			huh.NewOption("none: just the project", manifest.GuardNone),
		).Value(&a.guard))
	}
	if !p.isSet("agents") {
		fields = append(fields, huh.NewConfirm().Title("Add rules for coding agents?").
			Description("AGENTS.md files that explain the architecture.").Value(&a.agentRules))
	}
	if err := p.run(ctx, fields); err != nil {
		return err
	}
	for name, value := range chosen {
		a.options[name] = *value
	}
	if a.agentRules && !p.isSet("agents") {
		a.agents = scaffold.Agents()
	}
	return nil
}

func (p prompter) run(ctx context.Context, fields []huh.Field) error {
	if len(fields) == 0 {
		return nil
	}
	err := huh.NewForm(huh.NewGroup(fields...)).WithInput(p.in).WithOutput(p.out).
		WithAccessible(p.accessible).RunWithContext(ctx)
	if errors.Is(err, huh.ErrUserAborted) {
		return errors.New("cancelled, nothing was created")
	}
	return err
}

// checkDir reports problems while they can still be fixed.
func (p prompter) checkDir(dir string) error {
	if dir == "" {
		return errors.New("a directory is needed; use . for the current one")
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	if !p.isSet("name") {
		if err := scaffold.CheckName(filepath.Base(abs)); err != nil {
			return err
		}
	}
	return scaffold.CheckTarget(abs)
}
