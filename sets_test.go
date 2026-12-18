package toolbed

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/trebi-ai/agent-toolbed/harness"
	"github.com/trebi-ai/agent-toolbed/mcpauth"
	"github.com/trebi-ai/agent-toolbed/setpack"
)

const setTestLock = `version: 1
tools:
  jq:
    version: 1.7.1
    source: system
    bins: [jq]
`

type setTestAsker struct {
	allow   bool
	replace bool
	qs      []Question
}

func (a *setTestAsker) Confirm(_ context.Context, q Question) (bool, error) {
	a.qs = append(a.qs, q)
	if q.Kind == AskReplaceSet {
		return a.replace, nil
	}
	return a.allow, nil
}
func (a *setTestAsker) Choose(context.Context, Question, []Option) ([]string, error) {
	return nil, nil
}
func (a *setTestAsker) Secret(context.Context, Question) (string, error) { return "", nil }
func (a *setTestAsker) OpenURL(context.Context, string) error            { return nil }

func setTestData(t *testing.T, name, cfg, lock string, files map[string]string) []byte { //nolint:funcorder // test helper
	t.Helper()
	var buf bytes.Buffer
	w := setpack.NewWriter(&buf)
	if err := w.AddFile(setpack.ConfigName, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := w.AddFile(setpack.LockName, []byte(lock), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, p := range slices.Sorted(maps.Keys(files)) {
		if err := w.AddFile(p, []byte(files[p]), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(setpack.Manifest{Format: setpack.Format, Name: name}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestAddSetPlanAndConfirm(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	cfg := "version: 1\ntools:\n  jq:\n    from: github:jqlang/jq\n"
	data := setTestData(t, "demo", cfg, setTestLock, nil)
	ask := &noAsker{}
	var events []Event
	rep, err := m.open(Options{Asker: ask, Events: func(e Event) { events = append(events, e) }}).
		AddSet(t.Context(), bytes.NewReader(data), AddSetOptions{Origin: "a file"})
	if err != nil {
		t.Fatal(err)
	}
	if ask.q.Kind != AskAllowSet || ask.q.Text != "allow this set?" || ask.q.Default || ask.q.Subject != "demo" {
		t.Fatalf("question = %+v", ask.q)
	}
	if rep.Plan.Name != "demo" || rep.Plan.Origin != "a file" || len(rep.Plan.Tools) != 1 {
		t.Fatalf("plan = %+v", rep.Plan)
	}
	tool := rep.Plan.Tools[0]
	if tool.Name != "jq" || !tool.Have || tool.Version != "1.7.1" || tool.Source != "system" {
		t.Fatalf("tool = %+v", tool)
	}
	if rep.Change.Changed {
		t.Fatalf("change = %+v", rep.Change)
	}
	if _, err := os.Stat(m.home); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("no answer created the home: %v", err)
	}
	if len(events) != 0 {
		t.Fatalf("events = %+v", events)
	}
	rep, err = m.open(Options{Asker: yesAsker{}, Events: func(e Event) { events = append(events, e) }}).
		AddSet(t.Context(), bytes.NewReader(data), AddSetOptions{Origin: "a file"})
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Change.Changed || rep.Change.File != filepath.Join(m.home, "toolbed.yaml") {
		t.Fatalf("change = %+v", rep.Change)
	}
	cfgText := readFile(t, filepath.Join(m.home, "toolbed.yaml"))
	if !strings.Contains(cfgText, "set:demo") {
		t.Fatalf("config = %s", cfgText)
	}
	if got := readFile(t, filepath.Join(m.home, "sets", "demo", "toolbed.yaml")); got != cfg {
		t.Fatalf("set config = %q", got)
	}
	lock, err := LoadLock(filepath.Join(m.home, "toolbed.lock"))
	if err != nil {
		t.Fatal(err)
	}
	if e, ok := lock.Entry("jq"); !ok || e.Version != "1.7.1" {
		t.Fatalf("lock entry = %+v, %v", e, ok)
	}
	if len(rep.Lock.Added) != 1 || rep.Lock.Added[0].Tool != "jq" {
		t.Fatalf("lock merge = %+v", rep.Lock)
	}
	if rep.Sync == nil || len(rep.Sync.Results) != 1 || rep.Sync.Results[0].Err != nil {
		t.Fatalf("sync = %+v", rep.Sync)
	}
	if !slices.ContainsFunc(events, func(e Event) bool { return e.Kind == EventSetAdd }) {
		t.Fatalf("events = %+v", events)
	}
}

func TestAddSetSameTwice(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	data := setTestData(t, "demo", "version: 1\ntools:\n  jq:\n    from: github:jqlang/jq\n", setTestLock, nil)
	var events []Event
	b := m.open(Options{Asker: yesAsker{}, Events: func(e Event) { events = append(events, e) }})
	if _, err := b.AddSet(t.Context(), bytes.NewReader(data), AddSetOptions{Origin: "a file"}); err != nil {
		t.Fatal(err)
	}
	cfgBefore := readFile(t, filepath.Join(m.home, "toolbed.yaml"))
	lockBefore := readFile(t, filepath.Join(m.home, "toolbed.lock"))
	rep, err := b.AddSet(t.Context(), bytes.NewReader(data), AddSetOptions{Origin: "a file"})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Change.Changed || len(rep.Lock.Added) != 0 || rep.Sync != nil || len(rep.Lock.Differs) != 0 {
		t.Fatalf("second add = %+v", rep)
	}
	if got := readFile(t, filepath.Join(m.home, "toolbed.yaml")); got != cfgBefore {
		t.Fatalf("config changed: %s", got)
	}
	if got := readFile(t, filepath.Join(m.home, "toolbed.lock")); got != lockBefore {
		t.Fatalf("lock changed: %s", got)
	}
	if strings.Count(cfgBefore, "set:demo") != 1 {
		t.Fatalf("include repeats: %s", cfgBefore)
	}
	if !slices.ContainsFunc(events, func(e Event) bool { return e.Kind == EventSetAdd }) {
		t.Fatalf("events = %+v", events)
	}
}

func TestAddSetReplaceBackup(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	oldCfg := "version: 1\ntools:\n  jq:\n    from: github:jqlang/jq\n"
	newCfg := oldCfg + "    bins: [jq]\n"
	oldData := setTestData(t, "demo", oldCfg, setTestLock, nil)
	newData := setTestData(t, "demo", newCfg, setTestLock, nil)
	if _, err := m.open(Options{Asker: yesAsker{}}).AddSet(t.Context(), bytes.NewReader(oldData), AddSetOptions{Origin: "a file"}); err != nil {
		t.Fatal(err)
	}
	ask := &setTestAsker{allow: true, replace: false}
	rep, err := m.open(Options{Asker: ask}).AddSet(t.Context(), bytes.NewReader(newData), AddSetOptions{Origin: "a file"})
	if err != nil {
		t.Fatal(err)
	}
	if len(ask.qs) != 2 || ask.qs[1].Kind != AskReplaceSet || ask.qs[1].Default ||
		ask.qs[1].Text != "replace the set demo?" || !rep.Plan.Replaces {
		t.Fatalf("questions = %+v, plan = %+v", ask.qs, rep.Plan)
	}
	if got := readFile(t, filepath.Join(m.home, "sets", "demo", "toolbed.yaml")); got != oldCfg {
		t.Fatalf("set config changed after no: %q", got)
	}
	rep, err = m.open(Options{Asker: yesAsker{}}).AddSet(t.Context(), bytes.NewReader(newData),
		AddSetOptions{Origin: "a file", Replace: true})
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Plan.Replaces {
		t.Fatalf("plan does not tell replace: %+v", rep.Plan)
	}
	if got := readFile(t, filepath.Join(m.home, "sets", "demo", "toolbed.yaml")); got != newCfg {
		t.Fatalf("set config = %q", got)
	}
	backup := findSetBackup(t, m.home, "demo")
	if backup == "" || readFile(t, backup) != oldCfg {
		t.Fatalf("backup = %q", backup)
	}
}

func findSetBackup(t *testing.T, home, name string) string { //nolint:funcorder // test helper
	t.Helper()
	var out string
	err := filepath.WalkDir(filepath.Join(home, "backups"), func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && filepath.Base(p) == "toolbed.yaml" && filepath.Base(filepath.Dir(p)) == name &&
			filepath.Base(filepath.Dir(filepath.Dir(p))) == "sets" {
			out = p
		}
		return nil
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	return out
}

func TestAddSetLockDiffers(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	m.write(filepath.Join(m.home, "toolbed.lock"), `version: 1
tools:
  jq:
    version: 1.7.1
    source: github:jqlang/jq
`)
	newLock := strings.ReplaceAll(setTestLock, "1.7.1", "1.8.0")
	data := setTestData(t, "demo", "version: 1\ntools:\n  jq:\n    from: github:jqlang/jq\n", newLock, nil)
	rep, err := m.open(Options{Asker: yesAsker{}}).AddSet(t.Context(), bytes.NewReader(data),
		AddSetOptions{Origin: "a file", NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Lock.Differs) != 1 || rep.Lock.Differs[0] != (LockDiff{Tool: "jq", Here: "1.7.1", Other: "1.8.0"}) {
		t.Fatalf("differs = %+v", rep.Lock.Differs)
	}
	lock, err := LoadLock(filepath.Join(m.home, "toolbed.lock"))
	if err != nil {
		t.Fatal(err)
	}
	if e, _ := lock.Entry("jq"); e.Version != "1.7.1" {
		t.Fatalf("lock entry changed: %+v", e)
	}
}

func TestAddSetInto(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	yours := "version: 1\ntools:\n  rg:\n    from: github:BurntSushi/ripgrep\n"
	m.write(filepath.Join(m.home, "toolbed.yaml"), yours)
	agent := filepath.Join(m.root, "agent", "toolbed.yaml")
	m.write(agent, "version: 1\ntools:\n")
	data := setTestData(t, "demo", "version: 1\ntools:\n  jq:\n    from: github:jqlang/jq\n", setTestLock, nil)
	rep, err := m.open(Options{Asker: yesAsker{}}).AddSet(t.Context(), bytes.NewReader(data),
		AddSetOptions{Origin: "a file", Into: agent})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Change.File != agent || !rep.Change.Changed {
		t.Fatalf("change = %+v", rep.Change)
	}
	if got := readFile(t, filepath.Join(m.home, "toolbed.yaml")); got != yours {
		t.Fatalf("yours changed: %s", got)
	}
	if got := readFile(t, agent); !strings.Contains(got, "set:demo") {
		t.Fatalf("agent config = %s", got)
	}
	if rep.Sync == nil || len(rep.Sync.Results) != 1 || rep.Sync.Results[0].Err != nil {
		t.Fatalf("sync = %+v", rep.Sync)
	}
}

func TestAddSetSkillFromSet(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	installHarnesses(t, m, harness.Claude)
	cfg := "version: 1\ntools:\n  report-style:\n    skills: {from: \"set:report-style\"}\n"
	lock := "version: 1\ntools:\n"
	data := setTestData(t, "demo", cfg, lock, map[string]string{
		"skills/report-style/SKILL.md": "# Report\n",
	})
	rep, err := m.open(Options{Asker: yesAsker{}}).AddSet(t.Context(), bytes.NewReader(data), AddSetOptions{Origin: "a file"})
	if err != nil {
		t.Fatal(err)
	}
	setSkill := filepath.Join(m.home, "sets", "demo", "skills", "report-style")
	if _, err := os.Stat(filepath.Join(setSkill, "SKILL.md")); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(m.home, "skills", "report-style", "SKILL.md")); got != "# Report\n" {
		t.Fatalf("store copy = %q", got)
	}
	link := filepath.Join(m.user, ".claude", "skills", "report-style")
	if got, want := readLink(t, link), filepath.Join(m.home, "skills", "report-style"); got != want {
		t.Fatalf("link = %q, want %q", got, want)
	}
	if rep.Sync == nil || len(rep.Sync.Skills) == 0 || rep.Sync.Skills[0].Kind != SkillSet || rep.Sync.Skills[0].Action != SkillNew {
		t.Fatalf("sync skills = %+v", rep.Sync)
	}
}

func TestSkillSourceSet(t *testing.T) {
	t.Parallel()
	t.Run("resolve and follow", func(t *testing.T) {
		t.Parallel()
		m := newFakeMachine(t)
		m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ninclude: [set:team]\ntools:\n")
		m.write(filepath.Join(m.home, "toolbed.lock"), "version: 1\ntools:\n  report-style:\n    version: 1.0.0\n")
		setDir := filepath.Join(m.home, "sets", "team")
		m.write(filepath.Join(setDir, "toolbed.yaml"),
			"version: 1\ntools:\n  report-style:\n    skills: {from: \"set:report-style\"}\n")
		m.write(filepath.Join(setDir, "skills", "report-style", "SKILL.md"), "# One\n")
		var events []Event
		b := m.open(Options{Events: func(e Event) { events = append(events, e) }})
		rep, err := b.Sync(t.Context(), SyncOptions{Parts: []Part{PartSkills}})
		if err != nil {
			t.Fatal(err)
		}
		r := findSetSkillResult(t, rep, "report-style")
		if r.Action != SkillNew || r.Kind != SkillSet || r.Fresh != setTestHash(t, filepath.Join(setDir, "skills", "report-style")) {
			t.Fatalf("result = %+v", r)
		}
		m.write(filepath.Join(setDir, "skills", "report-style", "SKILL.md"), "# Two\n")
		events = nil
		rep, err = m.open(Options{Events: func(e Event) { events = append(events, e) }}).
			Sync(t.Context(), SyncOptions{Parts: []Part{PartSkills}})
		if err != nil {
			t.Fatal(err)
		}
		r = findSetSkillResult(t, rep, "report-style")
		if r.Action != SkillFollowed || r.Kind != SkillSet {
			t.Fatalf("follow result = %+v", r)
		}
		lock, err := LoadLock(filepath.Join(m.home, "toolbed.lock"))
		if err != nil {
			t.Fatal(err)
		}
		e, _ := lock.Entry("report-style")
		if e.Skills["report-style"].SHA256 != r.Fresh {
			t.Fatalf("lock skills = %+v, want %s", e.Skills, r.Fresh)
		}
		found := false
		for _, ev := range events {
			if ev.Kind == EventSkillChanged && ev.Tool == "report-style" && strings.Contains(ev.Text, "set copy") {
				found = true
			}
		}
		if !found {
			t.Fatalf("events = %+v", events)
		}
	})
	t.Run("not there", func(t *testing.T) {
		t.Parallel()
		m := newFakeMachine(t)
		m.write(filepath.Join(m.home, "toolbed.yaml"),
			"version: 1\ntools:\n  report-style:\n    skills: {from: \"set:report-style\"}\n")
		m.write(filepath.Join(m.home, "toolbed.lock"), "version: 1\ntools:\n  report-style:\n    version: 1.0.0\n")
		rep, err := m.open(Options{}).Sync(t.Context(), SyncOptions{Parts: []Part{PartSkills}})
		if err != nil {
			t.Fatal(err)
		}
		r := findSetSkillResult(t, rep, "report-style")
		if r.Action != SkillFailed || r.Err == nil || !errors.Is(r.Err, fs.ErrNotExist) ||
			!strings.Contains(r.Err.Error(), "skill source") {
			t.Fatalf("result = %+v", r)
		}
	})
}

func setTestHash(t *testing.T, dir string) string { //nolint:funcorder // test helper
	t.Helper()
	h, err := SkillHash(os.DirFS(dir))
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func findSetSkillResult(t *testing.T, rep SyncReport, name string) SkillResult { //nolint:funcorder // test helper
	t.Helper()
	for _, r := range rep.Skills {
		if r.Skill == name {
			return r
		}
	}
	t.Fatalf("no skill result %q in %+v", name, rep.Skills)
	return SkillResult{}
}

func TestFetchSetHTTPS(t *testing.T) {
	t.Parallel()
	data := []byte("version: 1\ntools:\n")
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(data)
	}))
	defer srv.Close()
	m := newFakeMachine(t)
	b := m.open(Options{HTTPClient: srv.Client()})
	rc, origin, err := b.FetchSet(t.Context(), srv.URL+"/team.toolbed.tgz")
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close() //nolint:errcheck // read only
	got, err := io.ReadAll(rc)
	if err != nil {
		t.Fatal(err)
	}
	if origin != srv.URL+"/team.toolbed.tgz" || !bytes.Equal(got, data) {
		t.Fatalf("origin = %q, body = %q", origin, got)
	}
	if _, _, err := b.FetchSet(t.Context(), "http://example.com/team.toolbed.tgz"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("http err = %v, want ErrInvalid", err)
	}
}

func TestRemoveSet(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	installHarnesses(t, m, harness.Claude)
	cfg := `version: 1
tools:
  jq:
    from: github:jqlang/jq
  report-style:
    skills: {from: "set:report-style"}
  github-mcp:
    from: npm:github-mcp-server
    mcp: {command: [github-mcp-server, stdio], env: [GITHUB_PERSONAL_ACCESS_TOKEN]}
`
	lock := setTestLock + "  github-mcp:\n    version: 1.0.0\n    source: system\n"
	data := setTestData(t, "demo", cfg, lock, map[string]string{
		"skills/report-style/SKILL.md": "# Report\n",
	})
	var events []Event
	addBed := m.open(Options{Asker: yesAsker{}})
	if _, err := addBed.AddSet(t.Context(), bytes.NewReader(data), AddSetOptions{Origin: "a file"}); err != nil {
		t.Fatal(err)
	}
	store, err := mcpauth.OpenStore(addBed.Home().MCPAuth(), mcpauth.StoreOptions{Backend: mcpauth.BackendFile})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetEnv("github-mcp", "GITHUB_PERSONAL_ACCESS_TOKEN", "secret-value"); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(m.user, ".claude", "skills", "report-style")
	if _, err := os.Lstat(link); err != nil {
		t.Fatal(err)
	}
	bed := m.open(Options{Events: func(e Event) { events = append(events, e) }})
	ch, err := bed.RemoveSet(t.Context(), "demo", RemoveSetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !ch.Changed || ch.File != filepath.Join(m.home, "toolbed.yaml") || len(ch.Lock) == 0 ||
		!slices.ContainsFunc(ch.Lock, func(l LockChange) bool { return l.Tool == "jq" && l.To == "" }) {
		t.Fatalf("change = %+v", ch)
	}
	if got := readFile(t, filepath.Join(m.home, "toolbed.yaml")); strings.Contains(got, "set:demo") {
		t.Fatalf("include stays: %s", got)
	}
	if _, err := os.Stat(filepath.Join(m.home, "sets", "demo")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("set folder stays: %v", err)
	}
	if findSetBackup(t, m.home, "demo") == "" {
		t.Fatal("no set backup")
	}
	if _, err := os.Lstat(link); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("skill link stays: %v", err)
	}
	if _, err := os.Stat(filepath.Join(m.prefix, "bin", "jq")); err != nil {
		t.Fatalf("installed jq copy went: %v", err)
	}
	if _, err := os.Stat(filepath.Join(m.bin.Path(), ".out", "uninstalled")); err == nil {
		t.Fatal("remove set ran brew uninstall")
	}
	val, err := store.Env("github-mcp", "GITHUB_PERSONAL_ACCESS_TOKEN")
	if err != nil || val != "secret-value" {
		t.Fatalf("store login = %q, %v", val, err)
	}
	if !slices.ContainsFunc(events, func(e Event) bool { return e.Kind == EventSetRemove }) {
		t.Fatalf("events = %+v", events)
	}
}

func TestRemoveSetNotThere(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	if _, err := m.open(Options{}).RemoveSet(t.Context(), "demo", RemoveSetOptions{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
	data := setTestData(t, "demo", "version: 1\ntools:\n  jq:\n    from: github:jqlang/jq\n", setTestLock, nil)
	if _, err := m.open(Options{Asker: yesAsker{}}).AddSet(t.Context(), bytes.NewReader(data),
		AddSetOptions{Origin: "a file", NoSync: true}); err != nil {
		t.Fatal(err)
	}
	_, err := m.open(Options{ReadOnly: true}).RemoveSet(t.Context(), "demo", RemoveSetOptions{})
	if !errors.Is(err, ErrReadOnly) {
		t.Fatalf("read-only err = %v, want ErrReadOnly", err)
	}
}
