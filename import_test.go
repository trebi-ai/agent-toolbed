package toolbed

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/trebi-ai/agent-toolbed/manager"
	"github.com/trebi-ai/agent-toolbed/sessionlog"
)

// logWorld writes synthetic Claude and Codex logs and repositories under a
// temp user home.
type logWorld struct {
	t      *testing.T
	home   string
	claude string
	codex  string
	n      int
}

// fakeOwners gives the packages of a map. Each command comes from brew,
// unless the map says otherwise.
type fakeOwners struct {
	pkgs  map[string][]manager.Package
	known []string
}

type fakeSources struct {
	block   bool
	sources map[string]Source
}

type addCall struct {
	name string
	o    AddOptions
}

type fakeAdder struct {
	mu     sync.Mutex
	calls  []addCall
	failAt int
}

type fakeDeclared struct {
	layers map[string]LayerName
	lock   map[string]LockEntry
}

var importSince = time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)

// repo makes a repository under the home and gives its root.
func (w *logWorld) repo(name string) string {
	w.t.Helper()
	root := filepath.Join(w.home, "src", name)
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o700); err != nil {
		w.t.Fatal(err)
	}
	return root
}

// sessions writes n Claude sessions in dir, each with the scripts.
func (w *logWorld) sessions(n int, dir string, scripts ...string) {
	w.t.Helper()
	for range n {
		w.n++
		var b strings.Builder
		for i, s := range scripts {
			line, _ := json.Marshal(map[string]any{"type": "assistant", "cwd": dir, "sessionId": fmt.Sprintf("s%d", w.n),
				"entrypoint": "cli", "timestamp": "2026-11-20T10:00:00Z",
				"message": map[string]any{"id": fmt.Sprintf("m%d_%d", w.n, i), "content": []any{map[string]any{"type": "tool_use", "id": fmt.Sprintf("t%d_%d", w.n, i), "name": "Bash", "input": map[string]string{"command": s}}}}})
			b.Write(append(line, '\n'))
		}
		w.write(filepath.Join(w.claude, "p", fmt.Sprintf("s%d.jsonl", w.n)), b.String())
	}
}

// codexSession writes one Codex session in dir.
func (w *logWorld) codexSession(dir, script string) {
	w.t.Helper()
	w.n++
	meta, _ := json.Marshal(map[string]any{"timestamp": "2026-11-20T10:00:00Z", "type": "session_meta",
		"payload": map[string]string{"id": fmt.Sprintf("c%d", w.n), "cwd": dir, "originator": "codex-tui"}})
	args, _ := json.Marshal(map[string]string{"cmd": script})
	call, _ := json.Marshal(map[string]any{"timestamp": "2026-11-20T10:00:01Z", "type": "response_item",
		"payload": map[string]string{"type": "function_call", "name": "exec_command", "arguments": string(args)}})
	w.write(filepath.Join(w.codex, "2026", "11", "20", fmt.Sprintf("rollout-2026-11-20T10-00-00-00000000-0000-7000-8000-%012x.jsonl", w.n)), string(meta)+"\n"+string(call)+"\n")
}

func (w *logWorld) write(p, text string) {
	w.t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		w.t.Fatal(err)
	}
}

func (w *logWorld) roots() []sessionlog.Root {
	return sessionlog.DefaultRoots(w.home, sessionlog.Env{})
}

func (o *fakeOwners) Owners(_ context.Context, managers, commands []string) (map[string][]manager.Package, error) {
	for _, m := range managers {
		if !slices.Contains(o.known, m) {
			return nil, fmt.Errorf("%w: %s", ErrUnknownManager, m)
		}
	}
	out := map[string][]manager.Package{}
	for _, c := range commands {
		for _, p := range o.pkgs[c] {
			if len(managers) == 0 || slices.Contains(managers, p.Manager) {
				out[c] = append(out[c], p)
			}
		}
	}
	return out, nil
}

func (s *fakeSources) FindSource(ctx context.Context, p manager.Package) (Source, error) {
	if s.block {
		select {}
	}
	if src, ok := s.sources[p.Name]; ok {
		return src, nil
	}
	return Source("aqua:x/" + p.Name), ctx.Err()
}

func (a *fakeAdder) Add(_ context.Context, name string, o AddOptions) (Change, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.calls = append(a.calls, addCall{name, o})
	if a.failAt > 0 && len(a.calls) == a.failAt {
		return Change{}, errors.New("disk full")
	}
	file := "/h/toolbed.yaml"
	if o.ProjectFile {
		file = filepath.Join(o.RepoRoot, RepoFileName)
	}
	return Change{File: file, Changed: true, Lock: []LockChange{{Tool: name, To: "1.0.0"}}}, nil
}

func (d fakeDeclared) Lookup(name string) (Declared, bool) {
	l, ok := d.layers[name]
	return Declared{Name: name, Layer: l}, ok
}

func (d fakeDeclared) Locked(name string) (LockEntry, bool) {
	e, ok := d.lock[name]
	return e, ok
}

func TestPlanGroups(t *testing.T) {
	t.Parallel()
	w, owners := groupWorld(t)
	plan, err := newTestImporter(w, owners, &fakeAdder{}).Plan(t.Context(), ImportSpec{Since: importSince})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]Group{"gh": GroupYours, "jq": GroupProject, "ripgrep": GroupAdHoc, "fd": GroupAdHoc,
		"imagemagick": GroupNoise, "prunetool": GroupNoise, "git": GroupBase, "sling": GroupDeclared}
	got := groupsOf(plan)
	for n, g := range want {
		if got[n] != g {
			t.Errorf("%s: group %q, want %q", n, got[n], g)
		}
	}
	var order []string
	for _, c := range plan.Candidates {
		order = append(order, c.Name)
	}
	if !slices.Equal(order, []string{"gh", "jq", "git", "fd", "ripgrep", "sling", "imagemagick", "prunetool"}) {
		t.Errorf("order = %v", order)
	}
	jq := plan.candidate("jq")
	if jq.Sessions != 6 || len(jq.Projects) != 2 || jq.Projects[0].Kind != ProjectRepo || !jq.Selected || jq.Target != TargetTools {
		t.Errorf("jq = %+v", jq)
	}
	if git := plan.candidate("git"); git.Selected || !slices.ContainsFunc(git.Warnings, func(w Warning) bool { return w.Code == WarnCloseVersion }) {
		t.Errorf("git = %+v", git)
	}
	if s := plan.candidate("sling"); s.Declared != string(LayerYours) || s.Target != TargetNone || s.Source != "" {
		t.Errorf("sling = %+v", s)
	}
	if plan.Scan.Files != w.n || plan.Scan.Sessions != w.n || !slices.Equal(plan.Scan.UsedBy, []string{"claude"}) {
		t.Errorf("scan = %+v", plan.Scan)
	}
}

func TestPlanMinSessions(t *testing.T) {
	t.Parallel()
	w := newLogWorld(t)
	w.sessions(2, w.repo("a"), "jq .")
	w.sessions(2, w.repo("b"), "jq .")
	im := newTestImporter(w, brewOwners(map[string]string{"jq": "jq"}), &fakeAdder{})
	for minSessions, want := range map[int]Group{0: GroupAdHoc, 2: GroupProject} {
		plan, err := im.Plan(t.Context(), ImportSpec{MinSessions: minSessions})
		if err != nil {
			t.Fatal(err)
		}
		if g := groupsOf(plan)["jq"]; g != want {
			t.Errorf("min %d: group %q, want %q", minSessions, g, want)
		}
	}
}

func TestPlanFrom(t *testing.T) {
	t.Parallel()
	w := newLogWorld(t)
	w.sessions(3, w.repo("a"), "jq . && gopls version")
	owners := brewOwners(map[string]string{"jq": "jq"})
	owners.add("go", "gopls", "gopls")
	im := newTestImporter(w, owners, &fakeAdder{})
	plan, err := im.Plan(t.Context(), ImportSpec{From: []string{"go"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Candidates) != 1 || plan.Candidates[0].Name != "gopls" || !slices.Equal(plan.Scan.From, []string{"go"}) {
		t.Fatalf("candidates = %+v", plan.Candidates)
	}
	if _, err := im.Plan(t.Context(), ImportSpec{From: []string{"nope"}}); !errors.Is(err, ErrUnknownManager) {
		t.Fatalf("err = %v", err)
	}
}

func TestPlanUsedBy(t *testing.T) {
	t.Parallel()
	skipWindowsPaths(t)
	w := newLogWorld(t)
	a := w.repo("a")
	w.sessions(1, a, "jq .")
	w.codexSession(a, "jq . && rg x")
	acme := filepath.Join(w.home, "acme")
	w.write(filepath.Join(acme, "projects", "p", "x.jsonl"), `{"type":"assistant","cwd":"`+a+`","sessionId":"x","message":{"id":"m1","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"rg y"}}]}}`+"\n")
	im := newTestImporter(w, brewOwners(map[string]string{"jq": "jq", "rg": "ripgrep"}), &fakeAdder{})
	plan, err := im.Plan(t.Context(), ImportSpec{UsedBy: []string{"codex"}})
	if err != nil {
		t.Fatal(err)
	}
	jq := plan.candidate("jq")
	if jq.Sessions != 1 || jq.UsedBy["codex"] != 1 || jq.UsedBy["claude"] != 0 || jq.Origins["codex-tui"] != 1 {
		t.Fatalf("jq = %+v", jq)
	}
	_, err = im.Plan(t.Context(), ImportSpec{UsedBy: []string{"acme"}})
	if !errors.Is(err, ErrUnknownLabel) || !strings.Contains(err.Error(), "claude, codex") {
		t.Fatalf("err = %v", err)
	}
	roots := append(w.roots(), sessionlog.Root{Label: "acme", Kind: sessionlog.KindClaude, Path: acme})
	plan, err = im.Plan(t.Context(), ImportSpec{UsedBy: []string{"acme"}, Roots: roots})
	if err != nil {
		t.Fatal(err)
	}
	if rg := plan.candidate("ripgrep"); rg == nil || rg.UsedBy["acme"] != 1 || len(plan.Candidates) != 1 {
		t.Fatalf("candidates = %+v", plan.Candidates)
	}
}

func TestPlanShellIsOutsideProjects(t *testing.T) {
	t.Parallel()
	w := newLogWorld(t)
	var hist strings.Builder
	for range 10 {
		hist.WriteString("jq .\n")
	}
	w.write(filepath.Join(w.home, ".bash_history"), hist.String())
	im := newTestImporter(w, brewOwners(map[string]string{"jq": "jq"}), &fakeAdder{})
	plan, err := im.Plan(t.Context(), ImportSpec{UsedBy: []string{"shell"}, MinSessions: 1})
	if err != nil {
		t.Fatal(err)
	}
	jq := plan.candidate("jq")
	if jq.OutsideSessions != 1 || len(jq.Projects) != 0 || jq.Group != GroupAdHoc || jq.Commands["jq"] != 10 {
		t.Fatalf("jq = %+v", jq)
	}
	if len(plan.Scan.NoTime) != 1 {
		t.Fatalf("no time = %v", plan.Scan.NoTime)
	}
}

func TestPlanPathMatchesOnlyOwnerBin(t *testing.T) {
	t.Parallel()
	skipWindowsPaths(t)
	w := newLogWorld(t)
	w.sessions(1, w.repo("a"), "/opt/brew/bin/jq .", "/tmp/jq .", "./jq .")
	im := newTestImporter(w, brewOwners(map[string]string{"jq": "jq"}), &fakeAdder{})
	plan, err := im.Plan(t.Context(), ImportSpec{})
	if err != nil {
		t.Fatal(err)
	}
	if jq := plan.candidate("jq"); jq == nil || jq.Commands["jq"] != 1 {
		t.Fatalf("candidates = %+v", plan.Candidates)
	}
}

func TestPlanManyOwners(t *testing.T) {
	t.Parallel()
	w := newLogWorld(t)
	w.sessions(1, w.repo("a"), "convert a.png b.jpg")
	owners := brewOwners(map[string]string{"convert": "imagemagick"})
	owners.add("brew", "graphicsmagick", "convert")
	plan, err := newTestImporter(w, owners, &fakeAdder{}).Plan(t.Context(), ImportSpec{})
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"imagemagick", "graphicsmagick"} {
		c := plan.candidate(n)
		if c == nil || !slices.ContainsFunc(c.Warnings, func(w Warning) bool { return w.Code == WarnManyOwners }) {
			t.Errorf("%s = %+v", n, c)
		}
	}
}

func TestPlanSourceTimeout(t *testing.T) {
	t.Parallel()
	w := newLogWorld(t)
	w.sessions(1, w.repo("a"), "jq .")
	im := NewImporter(ImporterDeps{Owners: brewOwners(map[string]string{"jq": "jq"}), Sources: &fakeSources{block: true},
		Declared: fakeDeclared{}, UserHome: w.home, SourceTimeout: 50 * time.Millisecond})
	plan, err := im.Plan(t.Context(), ImportSpec{})
	if err != nil {
		t.Fatal(err)
	}
	if jq := plan.candidate("jq"); jq.Source != "" || jq.Warnings[0].Code != WarnNoSource {
		t.Fatalf("jq = %+v", jq)
	}
}

func TestPlanNoCommandLines(t *testing.T) {
	t.Parallel()
	w := newLogWorld(t)
	w.sessions(3, w.repo("a"), `curl -H "Authorization: Bearer x" https://example.com | jq .`)
	plan, err := newTestImporter(w, brewOwners(map[string]string{"jq": "jq", "curl": "curl"}), &fakeAdder{}).Plan(t.Context(), ImportSpec{})
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(plan)
	if bytes.Contains(data, []byte("Bearer")) || len(plan.Candidates) != 2 {
		t.Fatalf("plan = %s", data)
	}
}

func TestPlanJSONContract(t *testing.T) {
	t.Parallel()
	skipWindowsPaths(t)
	w := newLogWorld(t)
	for _, r := range []string{"a", "b", "c"} {
		w.sessions(3, w.repo(r), "gh pr list | jq .")
	}
	w.codexSession(w.repo("a"), "gh api user")
	w.sessions(1, w.home, "gh auth status")
	owners := brewOwners(map[string]string{"gh": "gh", "jq": "jq"})
	plan, err := newTestImporter(w, owners, &fakeAdder{}).Plan(t.Context(), ImportSpec{Since: importSince, From: []string{"brew"}})
	if err != nil {
		t.Fatal(err)
	}
	plan.Next = "toolbed import --from brew --select gh,jq --yes"
	data, err := json.MarshalIndent(plan, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	data = append(bytes.ReplaceAll(data, []byte(w.home), []byte("/Users/u")), '\n')
	golden(t, filepath.Join("contract", "import-plan.v1.json"), data)
}

func TestSelect(t *testing.T) {
	t.Parallel()
	plan := &ImportPlan{Candidates: []Candidate{
		{Name: "imagemagick", Commands: map[string]int{"magick": 1, "convert": 2}},
		{Name: "graphicsmagick", Commands: map[string]int{"convert": 1}},
		{Name: "python@3.15", Commands: map[string]int{"python3": 4}},
	}}
	sel, err := plan.Select([]string{"magick", "python3", "imagemagick"})
	if err != nil || !slices.Equal(sel.Names, []string{"imagemagick", "python@3.15"}) {
		t.Fatalf("select = %v, %v", sel, err)
	}
	if _, err := plan.Select([]string{"pythn3"}); !errors.Is(err, ErrUnknownName) || !strings.Contains(err.Error(), "python3") {
		t.Fatalf("err = %v", err)
	}
	if _, err := plan.Select([]string{"convert"}); !errors.Is(err, ErrAmbiguous) {
		t.Fatalf("err = %v", err)
	}
}

func TestDefaultsExcludeBase(t *testing.T) {
	t.Parallel()
	w, owners := groupWorld(t)
	plan, err := newTestImporter(w, owners, &fakeAdder{}).Plan(t.Context(), ImportSpec{})
	if err != nil {
		t.Fatal(err)
	}
	if got := plan.Defaults().Names; !slices.Equal(got, []string{"gh", "jq"}) {
		t.Fatalf("defaults = %v", got)
	}
}

func TestApplyNeverInstalls(t *testing.T) {
	t.Parallel()
	w, owners := groupWorld(t)
	adder := &fakeAdder{}
	im := newTestImporter(w, owners, adder)
	plan, err := im.Plan(t.Context(), ImportSpec{})
	if err != nil {
		t.Fatal(err)
	}
	res, err := im.Apply(t.Context(), plan, Selection{Names: []string{"gh", "jq", "git", "sling"}}, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range adder.calls {
		if !c.o.NoInstall {
			t.Errorf("%s: install not off", c.name)
		}
	}
	if !slices.Equal(res.Tools, []string{"gh", "jq", "git"}) || !slices.Equal(res.Locked, res.Tools) || len(res.Skipped) != 1 {
		t.Fatalf("result = %+v", res)
	}
}

func TestApplyProjectFile(t *testing.T) {
	t.Parallel()
	skipWindowsPaths(t)
	w := newLogWorld(t)
	a, b := w.repo("a"), w.repo("b")
	folder := filepath.Join(w.home, "ws")
	w.sessions(3, a, "jq .")
	w.sessions(3, b, "jq .")
	w.sessions(3, filepath.Join(folder, "x"), "rg y")
	w.sessions(3, filepath.Join(folder, "x"), "true")
	adder := &fakeAdder{}
	im := newTestImporter(w, brewOwners(map[string]string{"jq": "jq", "rg": "ripgrep"}), adder)
	if err := os.MkdirAll(filepath.Join(folder, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	plan, err := im.Plan(t.Context(), ImportSpec{ProjectFile: true})
	if err != nil {
		t.Fatal(err)
	}
	rg := plan.candidate("ripgrep")
	if rg.Target != TargetProjectFile || rg.Warnings[0].Code != WarnNotRepository {
		t.Fatalf("ripgrep = %+v", rg)
	}
	res, err := im.Apply(t.Context(), plan, plan.Defaults(), false)
	if err != nil {
		t.Fatal(err)
	}
	want := []ProjectFileChange{{Path: filepath.Join(a, RepoFileName), Added: []string{"jq"}}, {Path: filepath.Join(b, RepoFileName), Added: []string{"jq"}}}
	if !slices.EqualFunc(res.ProjectFiles, want, func(x, y ProjectFileChange) bool { return x.Path == y.Path && slices.Equal(x.Added, y.Added) }) {
		t.Fatalf("project files = %+v", res.ProjectFiles)
	}
	if !slices.Equal(res.Tools, []string{"ripgrep"}) || len(res.Skipped) != 1 || !strings.HasPrefix(res.Skipped[0].Reason, string(WarnNotRepository)) {
		t.Fatalf("result = %+v", res)
	}
	data, err := json.MarshalIndent(res, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	golden(t, filepath.Join("contract", "import-result.v1.json"), append(bytes.ReplaceAll(data, []byte(w.home), []byte("/Users/u")), '\n'))
}

func TestApplyDryRun(t *testing.T) {
	t.Parallel()
	w, owners := groupWorld(t)
	dry, real := &fakeAdder{}, &fakeAdder{}
	plan, err := newTestImporter(w, owners, dry).Plan(t.Context(), ImportSpec{})
	if err != nil {
		t.Fatal(err)
	}
	a, err := newTestImporter(w, owners, dry).Apply(t.Context(), plan, plan.Defaults(), true)
	if err != nil {
		t.Fatal(err)
	}
	b, err := newTestImporter(w, owners, real).Apply(t.Context(), plan, plan.Defaults(), false)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range dry.calls {
		if !c.o.DryRun {
			t.Errorf("%s: no dry run", c.name)
		}
	}
	a.DryRun = false
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	if !bytes.Equal(ja, jb) {
		t.Fatalf("dry %s\nreal %s", ja, jb)
	}
}

func TestApplyStopsOnError(t *testing.T) {
	t.Parallel()
	w, owners := groupWorld(t)
	im := newTestImporter(w, owners, &fakeAdder{failAt: 2})
	plan, err := im.Plan(t.Context(), ImportSpec{})
	if err != nil {
		t.Fatal(err)
	}
	res, err := im.Apply(t.Context(), plan, plan.Defaults(), false)
	if err == nil || !strings.Contains(err.Error(), "import jq:") || !slices.Equal(res.Tools, []string{"gh"}) {
		t.Fatalf("err %v, result %+v", err, res)
	}
}

func TestBedOwners(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	b := m.open(Options{})
	got, err := b.Owners(t.Context(), nil, []string{"jq", "convert", "nope"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got["jq"][0].Name != "jq" || got["convert"][0].Name != "imagemagick" ||
		got["jq"][0].Path != filepath.Join(m.prefix, "bin", "jq") {
		t.Fatalf("owners = %+v", got)
	}
	if got, err := b.Owners(t.Context(), []string{"go"}, []string{"jq"}); err != nil || len(got) != 0 {
		t.Fatalf("go owners = %+v, %v", got, err)
	}
	if _, err := b.Owners(t.Context(), []string{"nope"}, nil); !errors.Is(err, ErrUnknownManager) {
		t.Fatalf("err = %v", err)
	}
}

func TestAddRepoRoot(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	other := filepath.Join(m.user, "src", "other")
	m.write(filepath.Join(other, ".git", "HEAD"), "ref: refs/heads/main\n")
	b := m.open(Options{})
	ch, err := b.Add(t.Context(), "jq", AddOptions{ProjectFile: true, RepoRoot: other, NoInstall: true, DryRun: true})
	if err != nil || ch.File != filepath.Join(other, RepoFileName) || len(ch.Lock) != 1 {
		t.Fatalf("dry run: %+v, %v", ch, err)
	}
	if _, err := os.Stat(ch.File); err == nil {
		t.Fatal("the dry run wrote the repository file")
	}
	if _, err := b.Add(t.Context(), "jq", AddOptions{ProjectFile: true, RepoRoot: other, NoInstall: true}); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(other, RepoFileName)); !strings.Contains(got, "jq") {
		t.Fatalf("repository file = %q", got)
	}
}

// golden compares data with a file. -update writes the file.
func golden(t *testing.T, path string, data []byte) {
	t.Helper()
	if *update {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if want := readFile(t, path); want != string(data) {
		t.Fatalf("%s differs:\n%s", path, data)
	}
}

func newLogWorld(t *testing.T) *logWorld {
	t.Helper()
	home := t.TempDir()
	return &logWorld{t: t, home: home, claude: filepath.Join(home, ".claude", "projects"), codex: filepath.Join(home, ".codex", "sessions")}
}

func brewOwners(cmds map[string]string) *fakeOwners {
	o := &fakeOwners{pkgs: map[string][]manager.Package{}, known: []string{"brew", "go"}}
	for c, pkg := range cmds {
		o.add("brew", pkg, c)
	}
	return o
}

func (o *fakeOwners) add(mgr, pkg, command string) {
	o.pkgs[command] = append(o.pkgs[command], manager.Package{Manager: mgr, Name: pkg, Version: "1.0.0",
		Path: filepath.Join("/opt", mgr, "bin", command)})
}

func newTestImporter(w *logWorld, owners *fakeOwners, adder *fakeAdder) *Importer {
	return NewImporter(ImporterDeps{Owners: owners, Sources: &fakeSources{sources: map[string]Source{"git": "system"}},
		Adder: adder, Declared: fakeDeclared{layers: map[string]LayerName{"sling": LayerYours}},
		Projects: NewProjectResolver(w.home, nil), UserHome: w.home})
}

// groupWorld has one tool for each group.
func groupWorld(t *testing.T) (*logWorld, *fakeOwners) {
	t.Helper()
	w := newLogWorld(t)
	a, b, c := w.repo("a"), w.repo("b"), w.repo("c")
	for _, r := range []string{a, b, c} {
		w.sessions(3, r, "gh pr list", "git status")
	}
	w.sessions(3, a, "jq . f")
	w.sessions(3, filepath.Join(b, "sub"), "cd .. && jq . f")
	w.sessions(2, a, "rg x")
	for i := range 6 {
		w.sessions(1, w.repo(fmt.Sprintf("r%d", i)), "fd x")
	}
	w.sessions(3, a, "import x.png", "prune now")
	w.sessions(3, a, "sling run")
	return w, brewOwners(map[string]string{"gh": "gh", "git": "git", "jq": "jq", "rg": "ripgrep", "fd": "fd",
		"import": "imagemagick", "prune": "prunetool", "sling": "sling"})
}

func groupsOf(p *ImportPlan) map[string]Group {
	out := map[string]Group{}
	for _, c := range p.Candidates {
		out[c.Name] = c.Group
	}
	return out
}

// skipWindowsPaths skips a test whose fixtures hold unix paths in JSON
// text or in golden files.
func skipWindowsPaths(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fixtures hold unix paths")
	}
}
