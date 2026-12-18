package harness

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"testing"
)

type fakeLayout struct {
	root    string
	folders []SkillFolder
}

func TestCoverAll(t *testing.T) {
	t.Parallel()
	l := newFakeLayout(t, nil)
	f := l.facts([]ID{Claude, Codex, OpenCode, OMP}, nil)
	cov := f.Cover([]ID{Claude, Codex, OpenCode, OMP}, Scope{})
	want := []string{filepath.Join(l.root, "claude-skills"), filepath.Join(l.root, "codex-skills")}
	if !slices.Equal(folderPaths(cov), want) {
		t.Fatalf("folders = %v, want %v", folderPaths(cov), want)
	}
	if len(cov.Twice) != 0 || len(cov.Missing) != 0 {
		t.Fatalf("cover = %+v", cov)
	}
}

func TestCoverOnlyGrok(t *testing.T) {
	t.Parallel()
	l := newFakeLayout(t, nil)
	f := l.facts([]ID{Grok}, nil)
	cov := f.Cover([]ID{Grok}, Scope{})
	if got, want := folderPaths(cov), []string{filepath.Join(l.root, "grok-skills")}; !slices.Equal(got, want) {
		t.Fatalf("folders = %v, want %v", got, want)
	}
}

func TestCoverVariant(t *testing.T) {
	t.Parallel()
	l := newFakeLayout(t, nil)
	f := l.facts([]ID{Claude, Codex, OpenCode, OMP}, nil)
	cov := f.Cover([]ID{Codex}, Scope{})
	if got, want := folderPaths(cov), []string{filepath.Join(l.root, "codex-skills")}; !slices.Equal(got, want) {
		t.Fatalf("folders = %v, want %v", got, want)
	}
}

func TestCoverNoExact(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	a := filepath.Join(root, "a")
	b := filepath.Join(root, "b")
	for _, p := range []string{a, b} {
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	f := Facts{
		fakeFolders: []SkillFolder{
			{Path: a, Readers: []ID{Claude, OMP}},
			{Path: b, Readers: []ID{Codex, OMP}},
		},
		fakeInstalled: map[ID]bool{Claude: true, Codex: true, OMP: true},
		fakeDedup:     map[ID]bool{},
	}
	cov := f.Cover([]ID{Claude, Codex, OMP}, Scope{})
	if !slices.Equal(folderPaths(cov), []string{a, b}) {
		t.Fatalf("folders = %v", folderPaths(cov))
	}
	if !slices.Contains(cov.Twice, OMP) {
		t.Fatalf("Twice = %v, want omp", cov.Twice)
	}
}

func TestCoverMissing(t *testing.T) {
	t.Parallel()
	l := newFakeLayout(t, nil)
	f := l.facts([]ID{Claude, Cursor}, nil)
	cov := f.Cover([]ID{Claude, Cursor}, Scope{})
	if !slices.Contains(cov.Missing, Cursor) {
		t.Fatalf("Missing = %v, want cursor", cov.Missing)
	}
	if got := folderPaths(cov); len(got) != 1 || got[0] != filepath.Join(l.root, "claude-skills") {
		t.Fatalf("folders = %v", got)
	}
}

func TestCoverDeterministic(t *testing.T) {
	t.Parallel()
	l := newFakeLayout(t, nil)
	f := l.facts([]ID{Claude, Codex, OpenCode, OMP}, nil)
	first := f.Cover([]ID{Claude, Codex, OpenCode, OMP}, Scope{})
	for range 100 {
		got := f.Cover([]ID{Claude, Codex, OpenCode, OMP}, Scope{})
		if !reflect.DeepEqual(got, first) {
			t.Fatalf("cover changed: %+v vs %+v", got, first)
		}
	}
}

func TestCoverDedups(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	a := filepath.Join(root, "a")
	b := filepath.Join(root, "b")
	for _, p := range []string{a, b} {
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, dedup := range []bool{true, false} {
		f := Facts{
			fakeFolders: []SkillFolder{
				{Path: a, Readers: []ID{Claude, OMP}},
				{Path: b, Readers: []ID{Codex, OMP}},
			},
			fakeInstalled: map[ID]bool{Claude: true, Codex: true, OMP: true},
			fakeDedup:     map[ID]bool{OMP: dedup},
		}
		cov := f.Cover([]ID{Claude, Codex, OMP}, Scope{})
		if dedup && len(cov.Twice) != 0 {
			t.Fatalf("dedup true: Twice = %v", cov.Twice)
		}
		if !dedup && !slices.Contains(cov.Twice, OMP) {
			t.Fatalf("dedup false: Twice = %v, want omp", cov.Twice)
		}
	}
}

func TestPlanYours(t *testing.T) {
	t.Parallel()
	l := newFakeLayout(t, nil)
	f := l.facts([]ID{Claude, Codex, OpenCode, OMP}, nil)
	store := filepath.Join(l.root, "store")
	if err := os.MkdirAll(filepath.Join(store, "humanizer"), 0o700); err != nil {
		t.Fatal(err)
	}
	userDir := filepath.Join(l.root, "claude-skills", "humanizer")
	if err := os.MkdirAll(userDir, 0o700); err != nil {
		t.Fatal(err)
	}
	p, err := LoadPlaced(filepath.Join(l.root, "placed.json"))
	if err != nil {
		t.Fatal(err)
	}
	pl := NewPlacer(PlacerOptions{Facts: f, Placed: p, Store: store})
	plan := pl.Plan([]SkillWant{{Name: "humanizer", Tool: "humanizer", Target: filepath.Join(store, "humanizer")}}, Scope{})
	if len(plan.Add) != 1 || plan.Add[0].Link != filepath.Join(l.root, "codex-skills", "humanizer") {
		t.Fatalf("Add = %+v", plan.Add)
	}
	found := false
	for _, n := range plan.Notes {
		if n.Kind == NoteYours && n.Path == userDir && slices.Equal(n.Harnesses, []ID{Claude, OpenCode, OMP}) {
			found = true
		}
	}
	if !found {
		t.Fatalf("Notes = %+v", plan.Notes)
	}
}

func TestPlanEdited(t *testing.T) {
	t.Parallel()
	l := newFakeLayout(t, nil)
	f := l.facts([]ID{Claude}, nil)
	store := filepath.Join(l.root, "store")
	if err := os.MkdirAll(filepath.Join(store, "a"), 0o700); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(l.root, "other")
	if err := os.MkdirAll(other, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(l.root, "claude-skills", "a")
	if err := makeLink(other, link); err != nil {
		t.Fatal(err)
	}
	p, err := LoadPlaced(filepath.Join(l.root, "placed.json"))
	if err != nil {
		t.Fatal(err)
	}
	p.SetSkill(PlacedSkill{Link: link, Target: filepath.Join(store, "a"), Tool: "a", Skill: "a"})
	pl := NewPlacer(PlacerOptions{Facts: f, Placed: p, Store: store})
	plan := pl.Plan([]SkillWant{{Name: "a", Tool: "a", Target: filepath.Join(store, "a")}}, Scope{})
	if len(plan.Add) != 0 || len(plan.Remove) != 1 || plan.Remove[0].Link != link {
		t.Fatalf("plan = %+v", plan)
	}
	if len(plan.Notes) == 0 || plan.Notes[0].Kind != NoteEdited {
		t.Fatalf("notes = %+v", plan.Notes)
	}
	if _, err := pl.Apply(t.Context(), plan); err != nil {
		t.Fatal(err)
	}
	if tgt, ok := linkTarget(link); !ok || !samePath(tgt, other) {
		t.Fatalf("the edited link changed: %q, %v", tgt, ok)
	}
	if _, ok := p.Skill(link); ok {
		t.Fatal("the record of the edited link stays")
	}
}

func TestPlanAdoptLocalLink(t *testing.T) {
	t.Parallel()
	l := newFakeLayout(t, nil)
	f := l.facts([]ID{Claude}, nil)
	store := filepath.Join(l.root, "store")
	local := filepath.Join(l.root, "local-skill")
	if err := os.MkdirAll(store, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(local, 0o700); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(l.root, "other")
	if err := os.MkdirAll(other, 0o700); err != nil {
		t.Fatal(err)
	}
	adopt := filepath.Join(l.root, "claude-skills", "foo")
	foreign := filepath.Join(l.root, "claude-skills", "bar")
	if err := makeLink(local, adopt); err != nil {
		t.Fatal(err)
	}
	if err := makeLink(other, foreign); err != nil {
		t.Fatal(err)
	}
	p, err := LoadPlaced(filepath.Join(l.root, "placed.json"))
	if err != nil {
		t.Fatal(err)
	}
	pl := NewPlacer(PlacerOptions{Facts: f, Placed: p, Store: store})
	plan := pl.Plan([]SkillWant{
		{Name: "foo", Tool: "foo", Target: local},
		{Name: "bar", Tool: "bar", Target: local},
	}, Scope{})
	if len(plan.Keep) != 1 || plan.Keep[0].Link != adopt {
		t.Fatalf("Keep = %+v", plan.Keep)
	}
	if len(plan.Add) != 0 {
		t.Fatalf("Add = %+v", plan.Add)
	}
	found := false
	for _, n := range plan.Notes {
		if n.Kind == NoteYours && n.Path == foreign {
			found = true
		}
	}
	if !found {
		t.Fatalf("Notes = %+v", plan.Notes)
	}
	if _, err := pl.Apply(t.Context(), plan); err != nil {
		t.Fatal(err)
	}
	if _, ok := p.Skill(adopt); !ok {
		t.Fatal("Apply did not add the adopted link to Placed")
	}
}

func TestPlanProjectSkipsUserName(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	userClaude := filepath.Join(root, "user-claude")
	projClaude := filepath.Join(root, "repo", ".claude", "skills")
	for _, p := range []string{filepath.Join(userClaude, "foo"), projClaude} {
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	f := Facts{
		fakeFolders: []SkillFolder{
			{Path: userClaude, Readers: []ID{Claude, OMP}},
			{Path: projClaude, Readers: []ID{Claude, OMP}, Project: true},
		},
		fakeInstalled: map[ID]bool{Claude: true, OMP: true},
	}
	store := filepath.Join(root, "store")
	if err := os.MkdirAll(filepath.Join(store, "foo"), 0o700); err != nil {
		t.Fatal(err)
	}
	p, err := LoadPlaced(filepath.Join(root, "placed.json"))
	if err != nil {
		t.Fatal(err)
	}
	pl := NewPlacer(PlacerOptions{Facts: f, Placed: p, Store: store})
	repo := filepath.Join(root, "repo")
	plan := pl.Plan([]SkillWant{{Name: "foo", Tool: "foo", Target: filepath.Join(store, "foo")}}, Scope{Project: repo})
	if len(plan.Add) != 0 {
		t.Fatalf("Add = %+v", plan.Add)
	}
	found := false
	for _, n := range plan.Notes {
		if n.Kind == NoteYours && n.Path == filepath.Join(userClaude, "foo") {
			found = true
		}
	}
	if !found {
		t.Fatalf("Notes = %+v", plan.Notes)
	}
}

func TestApplyRemovesOnlyOwned(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	store := filepath.Join(base, "store")
	if err := os.MkdirAll(filepath.Join(store, "a"), 0o700); err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(base, "skills")
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	owned := filepath.Join(folder, "owned")
	user := filepath.Join(folder, "user")
	for _, p := range []string{owned, user} {
		if err := makeLink(filepath.Join(store, "a"), p); err != nil {
			t.Fatal(err)
		}
	}
	p, err := LoadPlaced(filepath.Join(base, "placed.json"))
	if err != nil {
		t.Fatal(err)
	}
	p.SetSkill(PlacedSkill{Link: owned, Target: filepath.Join(store, "a"), Tool: "a", Skill: "a"})
	f := Facts{fakeInstalled: map[ID]bool{}}
	pl := NewPlacer(PlacerOptions{Facts: f, Placed: p, Store: store})
	plan := SkillPlan{Remove: []PlacedSkill{{Link: owned, Target: filepath.Join(store, "a"), Tool: "a", Skill: "a"}}}
	if _, err := pl.Apply(t.Context(), plan); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(owned); !os.IsNotExist(err) {
		t.Fatalf("the owned link stays: %v", err)
	}
	if _, err := os.Lstat(user); err != nil {
		t.Fatalf("the user link went: %v", err)
	}
	if _, ok := p.Skill(owned); ok {
		t.Fatal("the removed record stays")
	}
}

func TestApplyDryRun(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	store := filepath.Join(base, "store")
	if err := os.MkdirAll(filepath.Join(store, "a"), 0o700); err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(base, "skills")
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(folder, "a")
	p, err := LoadPlaced(filepath.Join(base, "placed.json"))
	if err != nil {
		t.Fatal(err)
	}
	pl := NewPlacer(PlacerOptions{Facts: Facts{}, Placed: p, Store: store, DryRun: true})
	plan := SkillPlan{Add: []SkillLink{{Link: link, Target: filepath.Join(store, "a"), Tool: "a", Skill: "a", Harnesses: []ID{Claude}}}}
	got, err := pl.Apply(t.Context(), plan)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Link != link {
		t.Fatalf("Apply = %+v", got)
	}
	if _, err := os.Lstat(link); !os.IsNotExist(err) {
		t.Fatalf("a dry run made a link: %v", err)
	}
	if len(p.Skills) != 0 {
		t.Fatalf("a dry run changed placed: %+v", p.Skills)
	}
}

func TestApplyPartialFailure(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("permission bits do not stop writes on Windows")
	}
	base := t.TempDir()
	store := filepath.Join(base, "store")
	if err := os.MkdirAll(filepath.Join(store, "a"), 0o700); err != nil {
		t.Fatal(err)
	}
	good := filepath.Join(base, "good")
	bad := filepath.Join(base, "bad")
	for _, d := range []string{good, bad} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(bad, 0o500); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(bad, 0o700) }()
	p, err := LoadPlaced(filepath.Join(base, "placed.json"))
	if err != nil {
		t.Fatal(err)
	}
	pl := NewPlacer(PlacerOptions{Facts: Facts{}, Placed: p, Store: store})
	plan := SkillPlan{Add: []SkillLink{
		{Link: filepath.Join(good, "a"), Target: filepath.Join(store, "a"), Tool: "a", Skill: "a"},
		{Link: filepath.Join(bad, "a"), Target: filepath.Join(store, "a"), Tool: "a", Skill: "a"},
	}}
	got, err := pl.Apply(t.Context(), plan)
	var le *LinkError
	if !errors.As(err, &le) {
		t.Fatalf("err = %v, want LinkError", err)
	}
	if len(got) != 1 || got[0].Link != filepath.Join(good, "a") {
		t.Fatalf("Apply = %+v", got)
	}
	if _, err := os.Lstat(filepath.Join(good, "a")); err != nil {
		t.Fatalf("the good link is missing: %v", err)
	}
}

func newFakeLayout(t *testing.T, installed []ID, extra ...SkillFolder) fakeLayout {
	t.Helper()
	root := t.TempDir()
	mk := func(name string, readers []ID, own ID, project bool) SkillFolder {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
		return SkillFolder{Path: p, Readers: readers, Own: own, Project: project}
	}
	folders := append([]SkillFolder{
		mk("claude-skills", []ID{Claude, OpenCode, OMP}, Claude, false),
		mk("codex-skills", []ID{Codex}, Codex, false),
		mk("agents-skills", []ID{Codex, OMP}, "", false),
		mk("grok-skills", []ID{Grok}, Grok, false),
	}, extra...)
	_ = installed
	return fakeLayout{root: root, folders: folders}
}

func (l fakeLayout) facts(installed []ID, dedup map[ID]bool) Facts {
	f := Facts{fakeFolders: l.folders, fakeInstalled: map[ID]bool{}, fakeDedup: dedup}
	for _, id := range installed {
		f.fakeInstalled[id] = true
	}
	return f
}

func folderPaths(c Cover) []string {
	var out []string
	for _, f := range c.Folders {
		out = append(out, f.Path)
	}
	return out
}
