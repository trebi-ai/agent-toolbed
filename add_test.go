package toolbed

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func TestAddPickCopy(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	alt := filepath.Join(m.root, "alt")
	gh := filepath.Join(alt, "Cellar", "gh", "2.0.0", "bin", "gh")
	m.exe(gh)
	m.symlink(filepath.Join("..", "Cellar", "gh", "2.0.0", "bin", "gh"), filepath.Join(alt, "bin", "gh"))
	m.exe(filepath.Join(m.prefix, "Cellar", "gh", "1.0.0", "bin", "gh"))
	m.symlink(filepath.Join("..", "Cellar", "gh", "1.0.0", "bin", "gh"), filepath.Join(m.prefix, "bin", "gh"))
	m.bin.File("brew.json", `{"formulae":[
 {"name":"gh","installed":[{"version":"1.0.0"}]},
 {"name":"jq","installed":[{"version":"1.7.1"}]}]}`)
	m.bin.Program("alt", "exit 0")
	m.write(filepath.Join(m.home, "managers", "alt.yaml"), `name: alt
label: Alt
platforms: [darwin, linux]
kind: system
detect: alt
owner:
  path: ["`+alt+`/Cellar/{name}/{version}/"]
bins: {path: "`+alt+`/Cellar/{name}/{version}/bin/*"}
`)
	m.path = []string{m.bin.Path(), filepath.Join(alt, "bin"), filepath.Join(m.prefix, "bin")}
	m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ntools:\n")

	ask := &pickAsker{}
	ch, err := m.open(Options{Asker: ask}).Add(t.Context(), "gh", AddOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if ask.q.Kind != AskPickCopy || ask.q.Subject != "gh" {
		t.Fatalf("question = %+v", ask.q)
	}
	if len(ch.Lock) != 1 || ch.Lock[0].Manager != "alt" || ch.Lock[0].To != "2.0.0" {
		t.Fatalf("lock = %+v", ch.Lock)
	}
	no := &noAsker{}
	_, err = m.open(Options{Asker: no}).Add(t.Context(), "gh", AddOptions{})
	want := "two copies of gh: nothing changed; put the copy that you want first on PATH"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
	if _, err := m.open(Options{}).Add(t.Context(), "gh", AddOptions{}); !errors.Is(err, ErrNeedsAnswer) {
		t.Fatalf("nil Asker err = %v, want ErrNeedsAnswer", err)
	}
}

// pickAsker says yes and records the question.
type pickAsker struct{ q Question }

func (a *pickAsker) Confirm(_ context.Context, q Question) (bool, error) {
	a.q = q
	return true, nil
}
func (a *pickAsker) Choose(context.Context, Question, []Option) ([]string, error) { return nil, nil }
func (a *pickAsker) Secret(context.Context, Question) (string, error)             { return "", nil }
func (a *pickAsker) OpenURL(context.Context, string) error                        { return nil }
