package cli

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/lein3000zzz/project-northstar/internal/bundle"
	"github.com/lein3000zzz/project-northstar/internal/manifest"
	"github.com/lein3000zzz/project-northstar/internal/scaffold"
)

// answers are the choices init needs, from flags or questions.
type answers struct {
	dir, name, language, architecture, module string
	guard                                     string
	options                                   map[string]string
	agentRules                                bool
	agents                                    []string
}

// complete asks for whatever the flags left open. isSet reports whether a flag
// was given, so that it is not asked about.
func (a *answers) complete(ctx context.Context, asker asker, catalog bundle.Catalog, isSet func(flag string) bool) error {
	var questions []question
	if a.dir == "" {
		questions = append(questions, question{
			title: "Which directory? Its name becomes the project's name.", flag: "a directory", value: &a.dir,
			validate: func(dir string) error {
				if strings.TrimSpace(dir) == "" {
					return errors.New("a directory is needed, use . for the current one")
				}
				dir, err := expandHome(dir)
				if err != nil {
					return err
				}
				_, _, err = target(dir, a.name)
				return err
			},
		})
	}
	if a.language == "" {
		q := question{title: "Which language?", flag: "--lang", value: &a.language}
		for _, name := range slices.Sorted(maps.Keys(catalog.Languages)) {
			q.choices = append(q.choices, choice{catalog.Languages[name].Title, name})
		}
		questions = append(questions, q)
	}
	answered := a.dir == ""
	if err := askAll(ctx, asker, questions); err != nil {
		return err
	}
	if answered {
		var err error
		if a.dir, err = expandHome(a.dir); err != nil {
			return err
		}
	}

	lang, err := catalog.Language(a.language)
	if err != nil {
		return err
	}
	questions = nil
	if a.architecture == "" {
		q := question{title: "Which architecture?", flag: "--arch", value: &a.architecture}
		for _, name := range slices.Sorted(maps.Keys(lang.Architectures)) {
			q.choices = append(q.choices, choice{name + ": " + lang.Architectures[name], name})
		}
		questions = append(questions, q)
	}
	if a.language == "go" && a.module == "" {
		questions = append(questions, question{
			title: "Which Go module path, such as github.com/you/orders?", flag: "--module", value: &a.module, validate: scaffold.CheckModule,
		})
	}
	chosen := map[string]*string{}
	for _, name := range slices.Sorted(maps.Keys(lang.Options)) {
		if isSet(name) {
			continue
		}
		value := lang.Options[name].Default
		chosen[name] = &value
		q := question{title: "Which " + lang.Options[name].Title + "?", flag: "--" + name, value: &value}
		for _, v := range lang.Options[name].Values {
			q.choices = append(q.choices, choice{v, v})
		}
		questions = append(questions, q)
	}
	if !isSet("guard") {
		questions = append(questions, question{
			title: "How strictly should the architecture be enforced?", flag: "--guard", value: &a.guard,
			choices: []choice{
				{"full: lint rules, CI, and northstar check", string(manifest.GuardFull)},
				{"lint: lint rules and CI", string(manifest.GuardLint)},
				{"none: just the project", string(manifest.GuardNone)},
			},
		})
	}
	rules := "no"
	if !isSet("agents") {
		questions = append(questions, question{
			title: "Add AGENTS.md files that explain the architecture to coding agents?", flag: "--agents", yesNo: true, value: &rules,
			choices: []choice{{"No", "no"}, {"Yes", "yes"}},
		})
	}
	if err := askAll(ctx, asker, questions); err != nil {
		return err
	}
	for name, value := range chosen {
		a.options[name] = *value
	}
	if rules == "yes" {
		a.agentRules, a.agents = true, scaffold.Agents()
	}
	return nil
}

func askAll(ctx context.Context, asker asker, questions []question) error {
	if len(questions) == 0 {
		return nil
	}
	return asker.ask(ctx, questions)
}

// expandHome does what a shell does with surrounding spaces and a leading "~",
// since no shell sees an answer. Creating a directory of that name would be a trap.
func expandHome(dir string) (string, error) {
	dir = strings.TrimSpace(dir)
	if !strings.HasPrefix(dir, "~") {
		return dir, nil
	}
	rest := dir[1:]
	if rest != "" && !os.IsPathSeparator(rest[0]) {
		return "", errors.New("only ~/ is understood, write out the full path")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, rest), nil
}
