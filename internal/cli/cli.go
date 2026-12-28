// Package cli defines the northstar command line.
package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"unicode"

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
	asker          asker // nil if nobody can answer
	source         fetch.Source
}

// Run executes the command line and returns the process exit code.
func Run(args []string, stdout, stderr io.Writer) int {
	return environment{
		stdin: os.Stdin, stdout: stdout, stderr: stderr, asker: findAsker(os.Stdin, stderr), source: fetch.Default(),
	}.run(args)
}

// findAsker returns how to ask questions here, or nil if a person is unlikely
// to be watching.
func findAsker(stdin *os.File, stderr io.Writer) asker {
	screen, ok := stderr.(*os.File)
	if !ok || os.Getenv("CI") != "" || !term.IsTerminal(fd(stdin)) || !term.IsTerminal(fd(screen)) {
		return nil
	}
	// Some terminals do not know their size, and the form cannot do without.
	width, height, err := term.GetSize(fd(screen))
	if os.Getenv("ACCESSIBLE") != "" || os.Getenv("TERM") == "dumb" || err != nil || width == 0 || height == 0 {
		return plainAsker{in: bufio.NewReader(stdin), out: screen}
	}
	return formAsker{in: stdin, out: screen}
}

func fd(file *os.File) int { return int(file.Fd()) } // #nosec G115 -- descriptors are small

func (env environment) run(args []string) int {
	if args == nil {
		args = []string{} // cobra reads os.Args when given nil
	}
	root := newRoot(env)
	root.SetArgs(args)
	root.SetIn(env.stdin)
	root.SetOut(env.stdout)
	root.SetErr(env.stderr)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// A second signal ends the process at once, should the first be ignored.
	context.AfterFunc(ctx, stop)
	err := root.ExecuteContext(ctx)
	switch {
	case err == nil:
		return exitOK
	case errors.Is(err, errViolations):
		return exitViolations
	default:
		_, _ = fmt.Fprintln(env.stderr, "error:", printable(err.Error()))
		return exitError
	}
}

// printable replaces control characters, because messages can quote text from
// downloaded files, and terminals act on some of them.
func printable(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return unicode.ReplacementChar
		}
		return r
	}, text)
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
