package toolbed

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// yesAsker says yes to each question.
type yesAsker struct{}

func (yesAsker) Confirm(context.Context, Question) (bool, error) { return true, nil }
func (yesAsker) Choose(_ context.Context, _ Question, opts []Option) ([]string, error) {
	var keys []string
	for _, o := range opts {
		if o.Selected {
			keys = append(keys, o.Key)
		}
	}
	return keys, nil
}
func (yesAsker) Secret(context.Context, Question) (string, error) { return "", nil }
func (yesAsker) OpenURL(context.Context, string) error            { return nil }

// noAsker says no to each question and records it.
type noAsker struct{ q Question }

func (a *noAsker) Confirm(_ context.Context, q Question) (bool, error) {
	a.q = q
	return false, nil
}
func (a *noAsker) Choose(context.Context, Question, []Option) ([]string, error) { return nil, nil }
func (a *noAsker) Secret(context.Context, Question) (string, error)             { return "", nil }
func (a *noAsker) OpenURL(context.Context, string) error                        { return nil }

// countAsker answers yes or no and counts each question.
type countAsker struct {
	yes bool
	n   int
	q   Question
}

func (a *countAsker) Confirm(_ context.Context, q Question) (bool, error) {
	a.n++
	a.q = q
	return a.yes, nil
}
func (a *countAsker) Choose(context.Context, Question, []Option) ([]string, error) {
	return nil, nil
}
func (a *countAsker) Secret(context.Context, Question) (string, error) { return "", nil }
func (a *countAsker) OpenURL(context.Context, string) error            { return nil }

func TestAskerNil(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	home := filepath.Join(m.root, "purge")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(home); err != nil {
		t.Fatal(err)
	}
	_, err := m.open(Options{Home: home}).Uninstall(t.Context(), UninstallOptions{Purge: true})
	if err == nil || !errors.Is(err, ErrNeedsAnswer) {
		t.Fatalf("err = %v, want ErrNeedsAnswer", err)
	}
	if _, serr := os.Stat(home); serr != nil {
		t.Fatal("the home was removed with no answer")
	}
}

func TestAskerConfirmNo(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	home := filepath.Join(m.root, "keep")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	ask := &noAsker{}
	rep, err := m.open(Options{Home: home, Asker: ask}).Uninstall(t.Context(), UninstallOptions{Purge: true})
	if err != nil {
		t.Fatal(err)
	}
	if ask.q.Kind != AskPurge || len(rep.Removed) != 0 {
		t.Fatalf("question %+v, report %+v", ask.q, rep)
	}
	if _, serr := os.Stat(home); serr != nil {
		t.Fatal("the home was removed after no")
	}
}
