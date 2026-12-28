package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"strings"

	"github.com/spf13/cobra"

	"github.com/lein3000zzz/project-northstar/internal/check"
	"github.com/lein3000zzz/project-northstar/internal/guard"
	"github.com/lein3000zzz/project-northstar/internal/manifest"
)

func newCheck() *cobra.Command {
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
			root, m, err := openProject(args)
			if err != nil {
				return err
			}
			violations, err := check.Run(cmd.Context(), root, m, runTool)
			if err != nil {
				return err
			}
			if err := reportCheck(cmd.OutOrStdout(), m, violations, asJSON); err != nil {
				return err
			}
			if len(violations) > 0 {
				return errViolations
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the result as JSON")
	return cmd
}

func newSync() *cobra.Command {
	return &cobra.Command{
		Use:   "sync [directory]",
		Short: "Update the generated linter configuration after changing " + manifest.FileName,
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			root, m, err := openProject(args)
			if err != nil {
				return err
			}
			changed, err := guard.Sync(root, m)
			if err != nil {
				return err
			}
			message := "Already up to date.\n"
			if len(changed) > 0 {
				message = "Updated " + strings.Join(changed, ", ") + "\n"
			}
			_, err = io.WriteString(cmd.OutOrStdout(), message)
			return err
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

func runTool(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...) // #nosec G204 -- fixed tools, with versions the manifest validates
	cmd.Dir = dir
	return cmd.Output()
}

func reportCheck(w io.Writer, m *manifest.Manifest, violations []check.Violation, asJSON bool) error {
	if asJSON {
		if violations == nil {
			violations = []check.Violation{} // an empty list, not null
		}
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(struct {
			OK         bool              `json:"ok"`
			Violations []check.Violation `json:"violations"`
		}{len(violations) == 0, violations})
	}
	if len(violations) == 0 {
		_, err := fmt.Fprintf(w, "OK: the %s architecture is intact.\n", m.Architecture)
		return err
	}
	var out strings.Builder
	for _, v := range violations {
		out.WriteString(v.File)
		if v.Line > 0 {
			fmt.Fprintf(&out, ":%d", v.Line)
		}
		fmt.Fprintf(&out, ": %s (%s)\n", v.Message, v.Rule)
	}
	noun := "violations"
	if len(violations) == 1 {
		noun = "violation"
	}
	fmt.Fprintf(&out, "\n%d %s of the %s architecture. The rules are in %s.\n",
		len(violations), noun, m.Architecture, manifest.FileName)
	_, err := io.WriteString(w, out.String())
	return err
}
