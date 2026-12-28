package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode"

	"github.com/lein3000zzz/lein3000-ui-cli-go/lein"
	"github.com/spf13/cobra"

	"github.com/lein3000zzz/project-northstar/internal/check"
	"github.com/lein3000zzz/project-northstar/internal/guard"
	"github.com/lein3000zzz/project-northstar/internal/manifest"
)

func newCheck(env environment) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "check [directory]",
		Short: "Check that a project still follows its architecture",
		Long: "Check the project in a directory, the current one by default, against its\n" +
			manifest.FileName + ".\n\n" +
			"Exits with 0 if the project follows its rules, 1 if it breaks any, and 2 if it\n" +
			"could not be checked.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			result, err := runCheck(cmd.Context(), args)
			if err != nil {
				if asJSON {
					err = errors.Join(err, writeJSON(env.stdout, checkResult{Error: err.Error(), Violations: []check.Violation{}}))
				}
				return err
			}
			if asJSON {
				err = writeJSON(env.stdout, result)
			} else {
				result.print(env.ui)
				err = env.ui.Err()
			}
			if err == nil && !result.OK {
				err = errViolations
			}
			return err
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the result as JSON")
	return cmd
}

func newSync(env environment) *cobra.Command {
	return &cobra.Command{
		Use:   "sync [directory]",
		Short: "Update the generated linter configuration after changing " + manifest.FileName,
		Args:  cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			root, m, err := openProject(args)
			if err != nil {
				return err
			}
			updated, removed, err := guard.Sync(root, m)
			if err != nil {
				return err
			}
			message := ""
			if len(updated) > 0 {
				message += "Updated " + strings.Join(updated, ", ") + "\n"
			}
			if len(removed) > 0 {
				message += "Removed " + strings.Join(removed, ", ") + "\n" +
					"The guard is off. Remove the lint and check targets from the Makefile and CI, they need these files.\n"
			}
			if message == "" {
				message = "Already up to date.\n"
			}
			env.ui.Printf("%s", message)
			return nil
		},
	}
}

func openProject(args []string) (string, *manifest.Manifest, error) {
	dir := "."
	if len(args) == 1 {
		dir = args[0]
	}
	root, err := manifest.FindRoot(dir)
	if err != nil {
		return "", nil, err
	}
	m, err := manifest.Load(root)
	return root, m, err
}

// checkResult is what check reports with --json.
type checkResult struct {
	OK           bool              `json:"ok"`
	Directory    string            `json:"directory,omitempty"`
	Architecture string            `json:"architecture,omitempty"`
	Error        string            `json:"error,omitempty"`
	Violations   []check.Violation `json:"violations"`
}

func runCheck(ctx context.Context, args []string) (checkResult, error) {
	root, m, err := openProject(args)
	if err != nil {
		return checkResult{}, err
	}
	violations, err := check.Run(ctx, root, m)
	if err != nil {
		return checkResult{}, err
	}
	if violations == nil {
		violations = []check.Violation{} // an empty JSON list, not null
	}
	return checkResult{
		OK: len(violations) == 0, Directory: root, Architecture: m.Architecture, Violations: violations,
	}, nil
}

func (r checkResult) print(ui *lein.Printer) {
	if r.OK {
		ui.Printf("OK: the %s architecture of %s is intact.\n", r.Architecture, r.Directory)
		return
	}
	var out strings.Builder
	for _, v := range r.Violations {
		out.WriteString(visible(v.File))
		if v.Line > 0 {
			fmt.Fprintf(&out, ":%d", v.Line)
		}
		fmt.Fprintf(&out, ": %s (%s)\n", v.Message, v.Rule)
	}
	noun := "violations"
	if len(r.Violations) == 1 {
		noun = "violation"
	}
	fmt.Fprintf(&out, "\n%d %s of the %s architecture in %s. The rules are in its %s.\n",
		len(r.Violations), noun, r.Architecture, r.Directory, manifest.FileName)
	ui.Printf("%s", out.String())
}

// visible quotes a name if printing it would drop characters.
func visible(name string) string {
	if strings.ContainsFunc(name, func(r rune) bool { return !unicode.IsPrint(r) }) {
		return strconv.Quote(name)
	}
	return name
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
