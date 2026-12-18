package toolbed

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestImportSelect(t *testing.T) {
	t.Parallel()
	m := importBedMachine(t)
	spec := importSpecForTest()
	res, err := m.open(Options{}).Import(t.Context(), ImportOptions{Spec: spec, Select: []string{"gh"}})
	if !errors.Is(err, ErrNeedsAnswer) || res == nil || res.Plan == nil {
		t.Fatalf("nil Asker: res %+v err %v", res, err)
	}
	ask := &chooseAsker{}
	res, err = m.open(Options{Asker: ask}).Import(t.Context(), ImportOptions{Spec: spec, Select: []string{"gh"}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(res.Tools, "gh") {
		t.Fatalf("result = %+v", res)
	}
	cfg := readTestText(t, filepath.Join(m.home, "toolbed.yaml"))
	if !strings.Contains(cfg, "gh:") {
		t.Fatalf("config =\n%s", cfg)
	}
	// Choose gets Selected for the yours and project groups.
	m2 := importBedMachine(t)
	ask = &chooseAsker{}
	if _, err := m2.open(Options{Asker: ask}).Import(t.Context(), ImportOptions{Spec: spec}); err != nil {
		t.Fatal(err)
	}
	if ask.opts["gh"].Key == "" || !ask.opts["gh"].Selected {
		t.Fatalf("gh option = %+v", ask.opts["gh"])
	}
	if ask.opts["jq"].Key == "" || !ask.opts["jq"].Selected {
		t.Fatalf("jq option = %+v", ask.opts["jq"])
	}
}

func importBedMachine(t *testing.T) *fakeMachine {
	t.Helper()
	m := newFakeMachine(t)
	m.fakeMise(fakeMiseLock)
	m.miseBin.File("registry.gh", "")
	m.miseBin.File("registry.jq", "")
	m.bin.File("brew.json", `{"formulae":[
 {"name":"gh","installed":[{"version":"2.0.0"}]},
 {"name":"jq","installed":[{"version":"1.7.1"}]}]}`)
	m.exe(filepath.Join(m.prefix, "Cellar", "gh", "2.0.0", "bin", "gh"))
	m.symlink(filepath.Join("..", "Cellar", "gh", "2.0.0", "bin", "gh"), filepath.Join(m.prefix, "bin", "gh"))
	w := &logWorld{t: t, home: m.user, claude: filepath.Join(m.user, ".claude", "projects"),
		codex: filepath.Join(m.user, ".codex", "sessions")}
	for _, r := range []string{"a", "b", "c"} {
		repo := w.repo(r)
		w.sessions(3, repo, "gh pr list")
	}
	w.sessions(3, w.repo("a"), "jq . f")
	return m
}

func importSpecForTest() ImportSpec {
	return ImportSpec{Since: importSince, From: []string{"brew"}, MinSessions: 3}
}

// chooseAsker records the choices and takes the selected keys.
type chooseAsker struct{ opts map[string]Option }

func (a *chooseAsker) Confirm(context.Context, Question) (bool, error) { return true, nil }
func (a *chooseAsker) Choose(_ context.Context, _ Question, opts []Option) ([]string, error) {
	a.opts = map[string]Option{}
	var keys []string
	for _, o := range opts {
		a.opts[o.Key] = o
		if o.Selected {
			keys = append(keys, o.Key)
		}
	}
	return keys, nil
}
func (a *chooseAsker) Secret(context.Context, Question) (string, error) { return "", nil }
func (a *chooseAsker) OpenURL(context.Context, string) error            { return nil }
