package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/lein3000zzz/lein3000-ui-cli-go/lein"
	"github.com/lein3000zzz/lein3000-ui-cli-go/lein/ask"
)

// question asks for one value: a choice if it has choices, text otherwise.
type question struct {
	title    string
	flag     string // that answers it
	choices  []choice
	yesNo    bool    // the choices are just no and yes, in this order
	value    *string // holds the default, receives the answer
	validate func(string) error
}

type choice struct{ label, value string }

// asker puts questions to a person. It returns lein.ErrCancelled or
// lein.ErrTerminated if they are not all answered.
type asker interface {
	ask(ctx context.Context, questions []question) error
}

// leinAsker asks interactively, on the default lein.Printer.
type leinAsker struct{}

func (leinAsker) ask(ctx context.Context, questions []question) error {
	for _, q := range questions {
		if ctx.Err() != nil {
			return lein.ErrCancelled
		}
		if err := q.askLein(); err != nil {
			return err
		}
	}
	return nil
}

func (q question) askLein() error {
	flag := ask.WithFlag(q.flag)
	if q.choices == nil {
		// Optional, so that validate explains what is wrong with an empty answer.
		answer, err := ask.Text(q.title, flag, ask.WithOptional(), ask.WithDefault(*q.value), ask.WithCheck(q.validate))
		if err == nil {
			*q.value = answer
		}
		return err
	}
	if q.yesNo {
		yes, err := ask.Confirm(q.title, flag)
		if err == nil && yes {
			*q.value = q.choices[1].value
		}
		return err
	}
	var labels []string
	chosen := 0
	for i, c := range q.choices {
		labels = append(labels, c.label)
		if c.value == *q.value {
			chosen = i
		}
	}
	i, err := ask.PickOne(q.title, labels, flag, ask.WithChosen(chosen))
	if err == nil {
		*q.value = q.choices[i].value
	}
	return err
}

// plainAsker asks one question per line. It suits screen readers and terminals
// without cursor control.
type plainAsker struct {
	in  *bufio.Reader
	out io.Writer
}

func (a plainAsker) ask(ctx context.Context, questions []question) error {
	for _, q := range questions {
		if err := a.askOne(ctx, q); err != nil {
			if errors.Is(err, lein.ErrCancelled) {
				_, _ = io.WriteString(a.out, "\ncancelled, nothing was created\n")
			}
			return err
		}
	}
	return nil
}

func (a plainAsker) askOne(ctx context.Context, q question) error {
	var text strings.Builder
	fmt.Fprintf(&text, "\n%s\n", q.title)
	prompt := "> "
	for i, c := range q.choices {
		fmt.Fprintf(&text, "  %d. %s\n", i+1, c.label)
		if c.value == *q.value {
			prompt = fmt.Sprintf("1-%d, or Enter for %d> ", len(q.choices), i+1)
		}
	}
	if q.choices != nil && prompt == "> " {
		prompt = fmt.Sprintf("1-%d> ", len(q.choices))
	}
	if _, err := io.WriteString(a.out, text.String()); err != nil {
		return err
	}
	for {
		if _, err := io.WriteString(a.out, prompt); err != nil {
			return err
		}
		line, err := a.readLine(ctx)
		if err != nil {
			return err
		}
		answer, err := q.parse(line)
		if err == nil {
			*q.value = answer
			return nil
		}
		if _, err := fmt.Fprintln(a.out, err); err != nil {
			return err
		}
	}
}

func (q question) parse(line string) (string, error) {
	if q.choices == nil {
		return line, q.validate(line)
	}
	if line == "" && *q.value != "" {
		return *q.value, nil
	}
	n, err := strconv.Atoi(line)
	if err != nil || n < 1 || n > len(q.choices) {
		return "", fmt.Errorf("enter a number from 1 to %d", len(q.choices))
	}
	return q.choices[n-1].value, nil
}

// readLine returns lein.ErrCancelled at the end of the input, so that closing it
// never counts as accepting the remaining defaults.
func (a plainAsker) readLine(ctx context.Context) (string, error) {
	type result struct {
		line string
		err  error
	}
	done := make(chan result, 1)
	// If ctx ends first, the read is abandoned. The process is about to exit.
	go func() {
		line, err := a.in.ReadString('\n')
		done <- result{line, err}
	}()
	select {
	case <-ctx.Done():
		return "", lein.ErrCancelled
	case r := <-done:
		if errors.Is(r.err, io.EOF) || ctx.Err() != nil {
			return "", lein.ErrCancelled
		}
		return strings.TrimSpace(r.line), r.err
	}
}
