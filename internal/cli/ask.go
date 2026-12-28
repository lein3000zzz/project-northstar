package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
)

var errCancelled = errors.New("cancelled, nothing was created")

// question asks for one value: a choice if it has choices, text otherwise.
type question struct {
	title, help string
	example     string // for text
	choices     []choice
	value       *string // holds the default, receives the answer
	validate    func(string) error
}

type choice struct{ label, value string }

// asker puts questions to a person. It returns errCancelled if they stop, or
// if ctx ends first.
type asker interface {
	ask(ctx context.Context, questions []question) error
}

// formAsker shows all questions at once in an interactive form.
type formAsker struct {
	in  io.Reader
	out io.Writer
}

func (a formAsker) ask(ctx context.Context, questions []question) error {
	var fields []huh.Field
	for _, q := range questions {
		if q.choices != nil {
			var options []huh.Option[string]
			for _, c := range q.choices {
				options = append(options, huh.NewOption(c.label, c.value))
			}
			fields = append(fields, huh.NewSelect[string]().Title(q.title).Description(q.help).Options(options...).Value(q.value))
			continue
		}
		fields = append(fields, huh.NewInput().Title(q.title).Description(q.help).Placeholder(q.example).Value(q.value).Validate(q.validate))
	}
	// Bubble Tea would treat SIGTERM as if the form had been submitted. ctx
	// ends on signals instead. WithProgramOptions must come first, because it
	// replaces what the others add.
	err := huh.NewForm(huh.NewGroup(fields...)).WithProgramOptions(tea.WithoutSignalHandler()).
		WithInput(a.in).WithOutput(a.out).RunWithContext(ctx)
	if ctx.Err() != nil || errors.Is(err, huh.ErrUserAborted) {
		return errCancelled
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
			return err
		}
	}
	return nil
}

func (a plainAsker) askOne(ctx context.Context, q question) error {
	var text strings.Builder
	fmt.Fprintf(&text, "\n%s\n", q.title)
	if q.help != "" {
		fmt.Fprintf(&text, "%s\n", q.help)
	}
	prompt := "> "
	if q.example != "" {
		prompt = "for example " + q.example + "> "
	}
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

// readLine returns errCancelled at the end of the input, so that closing it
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
		return "", errCancelled
	case r := <-done:
		if errors.Is(r.err, io.EOF) || ctx.Err() != nil {
			return "", errCancelled
		}
		return strings.TrimSpace(r.line), r.err
	}
}
