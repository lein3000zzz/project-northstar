// Package cli defines the northstar command line.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/lein3000zzz/project-northstar/internal/fetch"
)

// Exit codes. Scripts can tell a broken architecture from a failed command.
const (
	exitOK         = 0
	exitViolations = 1
	exitError      = 2
)

// errViolations means check ran and found problems, which it has reported.
var errViolations = errors.New("the architecture is broken")

// environment is what the commands need from the outside.
type environment struct {
	stdin          io.Reader
	stdout, stderr io.Writer
	// interactive means a person can answer questions; accessible means they
	// want plain ones.
	interactive, accessible bool
	source                  fetch.Source
}

// Run executes the command line and returns the process exit code.
func Run(args []string, stdout, stderr io.Writer) int {
	return environment{
		stdin: os.Stdin, stdout: stdout, stderr: stderr,
		interactive: isTerminal(os.Stdin) && isTerminal(stderr),
		accessible:  os.Getenv("ACCESSIBLE") != "" || os.Getenv("TERM") == "dumb",
		source:      fetch.Default(),
	}.run(args)
}

func isTerminal(stream any) bool {
	file, ok := stream.(*os.File)
	return ok && term.IsTerminal(int(file.Fd())) // #nosec G115 -- a file descriptor
}

func (env environment) run(args []string) int {
	if args == nil {
		args = []string{} // cobra reads os.Args when given nil
	}
	root := newRoot(env)
	root.SetArgs(args)
	root.SetIn(env.stdin)
	root.SetOut(env.stdout)
	root.SetErr(env.stderr)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	err := root.ExecuteContext(ctx)
	switch {
	case err == nil:
		return exitOK
	case errors.Is(err, errViolations):
		return exitViolations
	default:
		_, _ = fmt.Fprintln(env.stderr, "error:", err)
		return exitError
	}
}

func newRoot(env environment) *cobra.Command {
	root := &cobra.Command{
		Use:           "northstar",
		Short:         "Start a project in a chosen architecture and keep it there",
		Version:       buildVersion(),
		Args:          cobra.NoArgs,
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return cmd.Help()
		},
	}
	root.AddCommand(newInit(env), newCheck(), newSync())
	return root
}
