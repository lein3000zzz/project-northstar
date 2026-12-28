// Package cli defines the northstar command line.
package cli

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/lein3000zzz/lein3000-ui-cli-go/lein"
	"github.com/lein3000zzz/lein3000-ui-cli-go/lein/ask"
	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/lein3000zzz/project-northstar/internal/fetch"
)

// Exit codes. Scripts can tell a broken architecture from a failed command.
// lein.Report adds 130 for a cancelled command and 143 for a terminated one.
const (
	exitOK         = 0
	exitViolations = 1
	exitError      = 2
)

// errViolations means check ran and found problems, which it has reported.
var errViolations = errors.New("the architecture is broken")

// environment is what the commands need from the outside.
type environment struct {
	stdin  io.Reader
	stdout io.Writer     // for JSON
	ui     *lein.Printer // for everything a person reads
	asker  asker         // nil if nobody can answer
	source fetch.Source
}

// Run executes the command line and returns the process exit code.
func Run(args []string, stdout, stderr io.Writer) int {
	ui := lein.New(lein.WithOutputs(stdout, stderr))
	lein.SetDefault(ui) // where questions appear
	return environment{
		stdin: os.Stdin, stdout: stdout, ui: ui, asker: findAsker(os.Stdin, stderr), source: fetch.Default(),
	}.run(args)
}

// findAsker returns how to ask questions here, or nil if a person is unlikely
// to be watching.
func findAsker(stdin *os.File, stderr io.Writer) asker {
	screen, ok := stderr.(*os.File)
	if !ok || os.Getenv("CI") != "" || !term.IsTerminal(fd(stdin)) || !term.IsTerminal(fd(screen)) {
		return nil
	}
	if os.Getenv("ACCESSIBLE") != "" || !ask.CanAsk() {
		return plainAsker{in: bufio.NewReader(stdin), out: screen}
	}
	return leinAsker{}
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
	ctx, stop := untilSignal()
	defer stop()
	err := root.ExecuteContext(ctx)
	if err != nil && ctx.Err() != nil {
		err = context.Cause(ctx) // whatever failed, it failed because of the signal
	}
	if errors.Is(err, errViolations) {
		return exitViolations
	}
	code := env.ui.Report(err)
	if code == exitViolations {
		return exitError // 1 has a meaning of its own here
	}
	return code
}

// untilSignal returns a context that ends at the first signal to stop, with
// lein.ErrCancelled or lein.ErrTerminated as its cause. A second signal ends the
// process at once, should the first be ignored.
func untilSignal() (ctx context.Context, stop func()) {
	ctx, cancel := context.WithCancelCause(context.Background())
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	go func() {
		defer signal.Stop(signals)
		select {
		case <-ctx.Done():
		case s := <-signals:
			if s == syscall.SIGTERM {
				cancel(lein.ErrTerminated)
			} else {
				cancel(lein.ErrCancelled)
			}
		}
	}()
	return ctx, func() { cancel(nil) }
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
	root.AddCommand(newInit(env), newCheck(env), newSync(env))
	return root
}
