package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"

	"github.com/charmbracelet/huh"
	"golang.org/x/term"

	toolbed "github.com/trebi-ai/agent-toolbed"
)

// terminalAsker asks the questions of the library on a terminal.
type terminalAsker struct {
	in  io.Reader
	out io.Writer
	yes bool
}

// Confirm asks a yes or no question. With --yes it gives true. With no
// terminal it gives ErrNeedsAnswer.
func (a *terminalAsker) Confirm(_ context.Context, q toolbed.Question) (bool, error) {
	if a.yes {
		return true, nil
	}
	f, ok := a.terminal()
	if !ok {
		return false, toolbed.ErrNeedsAnswer
	}
	a.printDetail(q.Detail)
	suffix := "[y/N]"
	if q.Default {
		suffix = "[Y/n]"
	}
	fmt.Fprintf(a.out, "%s %s ", q.Text, suffix)
	var answer string
	_, _ = fmt.Fscanln(f, &answer) // an empty line takes Default
	if answer == "" {
		return q.Default, nil
	}
	return strings.EqualFold(answer, "y") || strings.EqualFold(answer, "yes"), nil
}

// Choose shows a list of choices. With --yes it gives the Selected keys.
// With no terminal it gives ErrNeedsAnswer.
func (a *terminalAsker) Choose(_ context.Context, q toolbed.Question, options []toolbed.Option) ([]string, error) {
	if a.yes {
		var keys []string
		for _, o := range options {
			if o.Selected {
				keys = append(keys, o.Key)
			}
		}
		return keys, nil
	}
	if _, ok := a.terminal(); !ok {
		return nil, toolbed.ErrNeedsAnswer
	}
	a.printDetail(q.Detail)
	opts := make([]huh.Option[string], len(options))
	for i, o := range options {
		opts[i] = huh.NewOption(fmt.Sprintf("%d) %s", i+1, o.Label), o.Key).Selected(o.Selected)
	}
	if len(opts) == 0 {
		return []string{}, nil
	}
	if !q.Multi {
		var key string
		err := huh.NewForm(huh.NewGroup(huh.NewSelect[string]().Title(q.Text).Options(opts...).Value(&key))).
			WithInput(a.in).WithOutput(a.out).Run()
		if errors.Is(err, huh.ErrUserAborted) {
			return nil, toolbed.ErrCanceled
		}
		if err != nil {
			return nil, err
		}
		return []string{key}, nil
	}
	keys := []string{}
	err := huh.NewForm(huh.NewGroup(huh.NewMultiSelect[string]().Title(q.Text).Options(opts...).Value(&keys))).
		WithInput(a.in).WithOutput(a.out).Run()
	if errors.Is(err, huh.ErrUserAborted) {
		return nil, toolbed.ErrCanceled
	}
	return keys, err
}

// Secret reads a secret with no echo. --yes alone does not answer it.
func (a *terminalAsker) Secret(_ context.Context, q toolbed.Question) (string, error) {
	f, ok := a.terminal()
	if !ok {
		return "", toolbed.ErrNeedsAnswer
	}
	a.printDetail(q.Detail)
	fmt.Fprintf(a.out, "%s: ", q.Text)
	b, err := term.ReadPassword(int(f.Fd()))
	fmt.Fprintln(a.out)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// OpenURL prints the address and opens the system browser. A failure of
// the opener is no error; the address stays on the screen for the paste.
func (a *terminalAsker) OpenURL(ctx context.Context, url string) error {
	if _, err := fmt.Fprintln(a.out, url); err != nil {
		return err
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.CommandContext(ctx, "open", url)
	case "windows":
		cmd = exec.CommandContext(ctx, "rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.CommandContext(ctx, "xdg-open", url)
	}
	if err := cmd.Run(); err != nil {
		_, _ = fmt.Fprintln(a.out, "no browser opened; paste the address of the last page:")
	}
	return nil
}

// Paste reads the address of the last page from the terminal.
func (a *terminalAsker) Paste(ctx context.Context) (string, error) {
	f, ok := a.terminal()
	if !ok {
		<-ctx.Done()
		return "", ctx.Err()
	}
	if _, err := fmt.Fprint(a.out, "Paste the address from the browser: "); err != nil {
		return "", err
	}
	line, err := bufio.NewReader(f).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

// printDetail writes the detail lines of a question.
func (a *terminalAsker) printDetail(detail []string) {
	for _, d := range detail {
		fmt.Fprintln(a.out, d)
	}
}

// terminal gives the input file when it is a terminal.
func (a *terminalAsker) terminal() (*os.File, bool) {
	f, ok := a.in.(*os.File)
	if !ok {
		return nil, false
	}
	if !term.IsTerminal(int(f.Fd())) {
		return nil, false
	}
	return f, true
}
