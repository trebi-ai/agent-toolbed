package toolbed

import (
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/trebi-ai/agent-toolbed/internal/fakebin"
)

const skillToolLock = `version: 1
tools:
  tool:
    version: 1.0.0
`

func TestSyncCommandSkillNew(t *testing.T) {
	t.Parallel()
	m, d := newSkillMachine(t)
	d.SkillCLI("mycli", map[string]string{"notes": "# Notes v1\n"})
	m.write(filepath.Join(m.home, "toolbed.yaml"), commandSkillConfig())
	m.write(filepath.Join(m.home, "toolbed.lock"), skillToolLock)
	b := m.open(Options{})
	rep, err := b.Sync(t.Context(), SyncOptions{})
	if err != nil {
		t.Fatal(err)
	}
	r := findSkillResult(t, rep, "notes")
	if r.Action != SkillNew || r.Kind != SkillCommand || r.Tool != "tool" || !strings.HasPrefix(r.Fresh, "sha256:") || !rep.LockChanged {
		t.Fatalf("result = %+v, lock changed %v", r, rep.LockChanged)
	}
	if got := readFile(t, filepath.Join(m.home, "skills", "notes", "SKILL.md")); got != "# Notes v1\n" {
		t.Fatalf("store copy = %q", got)
	}
	lock, err := LoadLock(filepath.Join(m.home, "toolbed.lock"))
	if err != nil {
		t.Fatal(err)
	}
	e, _ := lock.Entry("tool")
	if e.Skills["notes"].SHA256 != r.Fresh {
		t.Fatalf("lock skills = %+v, want %s", e.Skills, r.Fresh)
	}
	if entries, err := os.ReadDir(filepath.Join(m.home, "cache", "skills")); err == nil && len(entries) != 0 {
		t.Fatalf("temporary skill folders stay: %v", entries)
	}
	t.Run("argv has the temp dir", func(t *testing.T) {
		m, d := newSkillMachine(t)
		d.File("argv", "")
		d.Program("argcli", `echo "$@" >"$FAKE_DIR/.out/argv"
dir="$3"
/bin/mkdir -p "$dir/notes"
echo "# Arg notes" >"$dir/notes/SKILL.md"`)
		m.write(filepath.Join(m.home, "toolbed.yaml"),
			"version: 1\ntools:\n  tool:\n    skills: {command: [argcli, skills, --setup, \"{dir}\"]}\n")
		m.write(filepath.Join(m.home, "toolbed.lock"), skillToolLock)
		rep, err := m.open(Options{}).Sync(t.Context(), SyncOptions{Parts: []Part{PartSkills}})
		if err != nil {
			t.Fatal(err)
		}
		if r := findSkillResult(t, rep, "notes"); r.Action != SkillNew {
			t.Fatalf("result = %+v", r)
		}
		argvData, err := os.ReadFile(filepath.Join(d.Path(), ".out", "argv"))
		if err != nil {
			t.Fatal(err)
		}
		argv := strings.TrimSpace(string(argvData))
		if strings.Contains(argv, "{dir}") || !strings.Contains(argv, filepath.Join("cache", "skills")) {
			t.Fatalf("argv = %q", argv)
		}
		fields := strings.Fields(argv)
		if len(fields) != 3 || fields[2] == "" {
			t.Fatalf("argv = %q", argv)
		}
		if _, err := os.Stat(fields[2]); !os.IsNotExist(err) {
			t.Fatalf("the temp dir stays: %v", err)
		}
	})
}

func TestSyncCommandSkillSame(t *testing.T) {
	t.Parallel()
	m, d := newSkillMachine(t)
	d.SkillCLI("mycli", map[string]string{"notes": "# Notes\n"})
	m.write(filepath.Join(m.home, "toolbed.yaml"), commandSkillConfig())
	m.write(filepath.Join(m.home, "toolbed.lock"), skillToolLock)
	if _, err := m.open(Options{}).Sync(t.Context(), SyncOptions{}); err != nil {
		t.Fatal(err)
	}
	before := readFile(t, filepath.Join(m.home, "toolbed.lock"))
	rep, err := m.open(Options{}).Sync(t.Context(), SyncOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if r := findSkillResult(t, rep, "notes"); r.Action != SkillSame || rep.LockChanged {
		t.Fatalf("result = %+v, lock changed %v", r, rep.LockChanged)
	}
	if after := readFile(t, filepath.Join(m.home, "toolbed.lock")); after != before {
		t.Fatalf("a second sync changed the lock:\n%s", after)
	}
}

func TestSyncCommandSkillPointerChanged(t *testing.T) {
	t.Parallel()
	m, d := newSkillMachine(t)
	d.SkillCLI("mycli", map[string]string{"notes": "# Notes v1\n"})
	m.write(filepath.Join(m.home, "toolbed.yaml"), commandSkillConfig())
	m.write(filepath.Join(m.home, "toolbed.lock"), skillToolLock)
	first, err := m.open(Options{}).Sync(t.Context(), SyncOptions{})
	if err != nil {
		t.Fatal(err)
	}
	r1 := findSkillResult(t, first, "notes")
	lockBefore := readFile(t, filepath.Join(m.home, "toolbed.lock"))
	d.SkillCLI("mycli", map[string]string{"notes": "# Notes v2\n"})
	second, err := m.open(Options{}).Sync(t.Context(), SyncOptions{})
	if err != nil {
		t.Fatal(err)
	}
	r2 := findSkillResult(t, second, "notes")
	if r2.Action != SkillChanged || r2.Locked != r1.Fresh || r2.Fresh == r1.Fresh || second.LockChanged {
		t.Fatalf("result = %+v, first %+v, lock changed %v", r2, r1, second.LockChanged)
	}
	if got := readFile(t, filepath.Join(m.home, "skills", "notes", "SKILL.md")); got != "# Notes v1\n" {
		t.Fatalf("store copy = %q, want the locked copy", got)
	}
	if got := readFile(t, filepath.Join(m.home, "toolbed.lock")); got != lockBefore {
		t.Fatalf("lock changed:\n%s", got)
	}
	st, err := loadMachine(filepath.Join(m.home, "cache", "machine.json"))
	if err != nil {
		t.Fatal(err)
	}
	if st.Skills["notes"].Fresh != r2.Fresh || st.Skills["notes"].Tool != "tool" {
		t.Fatalf("machine skills = %+v", st.Skills)
	}
}

func TestSyncCommandSkillVersionChanged(t *testing.T) {
	t.Parallel()
	m, d := newSkillMachine(t)
	d.SkillCLI("mycli", map[string]string{"notes": "# Notes v1\n"})
	m.write(filepath.Join(m.home, "toolbed.yaml"), commandSkillConfig())
	m.write(filepath.Join(m.home, "toolbed.lock"), skillToolLock)
	if _, err := m.open(Options{}).Sync(t.Context(), SyncOptions{}); err != nil {
		t.Fatal(err)
	}
	lockPath := filepath.Join(m.home, "toolbed.lock")
	l, err := LoadLock(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	e, _ := l.Entry("tool")
	e.Version = "2.0.0"
	l.Set("tool", e)
	if err := l.Save(); err != nil {
		t.Fatal(err)
	}
	lockBefore := readFile(t, lockPath)
	d.SkillCLI("mycli", map[string]string{"notes": "# Notes v2\n"})
	rep, err := m.open(Options{}).Sync(t.Context(), SyncOptions{})
	if err != nil {
		t.Fatal(err)
	}
	r := findSkillResult(t, rep, "notes")
	if r.Action != SkillVersionChanged || rep.LockChanged {
		t.Fatalf("result = %+v, lock changed %v", r, rep.LockChanged)
	}
	if got := readFile(t, filepath.Join(m.home, "skills", "notes", "SKILL.md")); got != "# Notes v1\n" {
		t.Fatalf("store copy = %q", got)
	}
	if got := readFile(t, lockPath); got != lockBefore {
		t.Fatalf("lock changed:\n%s", got)
	}
}

func TestSyncCommandSkillNoStoreCopy(t *testing.T) {
	t.Parallel()
	m, d := newSkillMachine(t)
	d.SkillCLI("mycli", map[string]string{"notes": "# Notes v1\n"})
	m.write(filepath.Join(m.home, "toolbed.yaml"), commandSkillConfig())
	m.write(filepath.Join(m.home, "toolbed.lock"), skillToolLock)
	if _, err := m.open(Options{}).Sync(t.Context(), SyncOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(m.home, "skills", "notes")); err != nil {
		t.Fatal(err)
	}
	d.SkillCLI("mycli", map[string]string{"notes": "# Notes v2\n"})
	rep, err := m.open(Options{}).Sync(t.Context(), SyncOptions{})
	if err != nil {
		t.Fatal(err)
	}
	r := findSkillResult(t, rep, "notes")
	if r.Action != SkillChanged || !containsString(r.Notes, "no locked copy here") {
		t.Fatalf("result = %+v", r)
	}
	if got := readFile(t, filepath.Join(m.home, "skills", "notes", "SKILL.md")); got != "# Notes v2\n" {
		t.Fatalf("store copy = %q, want the fresh copy", got)
	}
}

func TestSyncCommandSkillTimeout(t *testing.T) {
	t.Parallel()
	m, d := newSkillMachine(t)
	d.Program("slowcli", "/bin/sleep 5")
	m.write(filepath.Join(m.home, "toolbed.yaml"),
		"version: 1\ntools:\n  tool:\n    skills: {command: [slowcli, skills, --setup, \"{dir}\"]}\n")
	m.write(filepath.Join(m.home, "toolbed.lock"), skillToolLock)
	b := m.open(Options{})
	b.skillTimeout = 150 * time.Millisecond
	start := time.Now()
	rep, err := b.Sync(t.Context(), SyncOptions{Parts: []Part{PartSkills}})
	if err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("the timeout took %v", time.Since(start))
	}
	r := findSkillResult(t, rep, "tool")
	if r.Action != SkillFailed || r.Err == nil || !strings.Contains(r.Err.Error(), "timeout") {
		t.Fatalf("result = %+v", r)
	}
}

func TestSyncCommandSkillNone(t *testing.T) {
	t.Parallel()
	m, d := newSkillMachine(t)
	d.SkillCLI("emptycli", map[string]string{})
	m.write(filepath.Join(m.home, "toolbed.yaml"),
		"version: 1\ntools:\n  tool:\n    skills: {command: [emptycli, skills, --setup, \"{dir}\"]}\n")
	m.write(filepath.Join(m.home, "toolbed.lock"), skillToolLock)
	rep, err := m.open(Options{}).Sync(t.Context(), SyncOptions{Parts: []Part{PartSkills}})
	if err != nil {
		t.Fatal(err)
	}
	r := findSkillResult(t, rep, "tool")
	if r.Action != SkillFailed || !errors.Is(r.Err, ErrSkillSource) {
		t.Fatalf("result = %+v, want ErrSkillSource", r)
	}
}

type ghState struct {
	mu          sync.Mutex
	commits     int
	tarballs    int
	auth        []string
	commitHex   string
	tar         []byte
	commitPaths []string
}

func (s *ghState) serve(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.auth = append(s.auth, r.Header.Get("Authorization"))
		switch {
		case strings.Contains(r.URL.Path, "/commits/"):
			s.commits++
			s.commitPaths = append(s.commitPaths, r.URL.Path)
			s.mu.Unlock()
			_, _ = w.Write([]byte(s.commitHex + "\n"))
		case strings.Contains(r.URL.Path, "/tarball/"):
			s.tarballs++
			s.mu.Unlock()
			_, _ = w.Write(s.tar)
		default:
			s.mu.Unlock()
			http.NotFound(w, r)
		}
	}))
}

func (s *ghState) counts() (int, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.commits, s.tarballs
}

func TestSyncGitHubSkill(t *testing.T) {
	t.Parallel()
	commit := strings.Repeat("ab", 20)
	tarData := makeTar(t, []tarFile{{name: "owner-repo-x/skills/humanizer/SKILL.md", body: "# Humanizer\n"}})
	st := &ghState{commitHex: commit, tar: tarData}
	srv := st.serve(t)
	defer srv.Close()
	m := newFakeMachine(t)
	m.write(filepath.Join(m.home, "toolbed.yaml"), githubSkillConfig())
	m.write(filepath.Join(m.home, "toolbed.lock"), "version: 1\ntools: {}\n")
	rep, err := m.open(Options{GitHubAPI: srv.URL, HTTPClient: srv.Client(),
		Getenv: func(k string) string {
			if k == "GITHUB_TOKEN" {
				return "secret"
			}
			return ""
		}}).Sync(t.Context(), SyncOptions{})
	if err != nil {
		t.Fatal(err)
	}
	r := findSkillResult(t, rep, "humanizer")
	if r.Action != SkillNew || r.Kind != SkillGitHub || r.Commit != commit || !rep.LockChanged {
		t.Fatalf("result = %+v, lock changed %v", r, rep.LockChanged)
	}
	if got := readFile(t, filepath.Join(m.home, "skills", "humanizer", "SKILL.md")); got != "# Humanizer\n" {
		t.Fatalf("store copy = %q", got)
	}
	lock, err := LoadLock(filepath.Join(m.home, "toolbed.lock"))
	if err != nil {
		t.Fatal(err)
	}
	e, _ := lock.Entry("humanizer")
	if e.Skills["humanizer"].SHA256 != r.Fresh || e.Skills["humanizer"].Commit != commit {
		t.Fatalf("lock skills = %+v", e.Skills)
	}
	commits, tarballs := st.counts()
	if commits != 1 || tarballs != 1 {
		t.Fatalf("commits %d, tarballs %d", commits, tarballs)
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if len(st.auth) == 0 || st.auth[0] != "Bearer secret" {
		t.Fatalf("auth = %v", st.auth)
	}
	if len(st.commitPaths) != 1 || st.commitPaths[0] != "/repos/owner/repo/commits/HEAD" {
		t.Fatalf("commit paths = %v", st.commitPaths)
	}
}

func TestSyncGitHubLockedCommit(t *testing.T) {
	t.Parallel()
	commit := strings.Repeat("cd", 20)
	text := "# Humanizer\n"
	tarData := makeTar(t, []tarFile{{name: "owner-repo-x/skills/humanizer/SKILL.md", body: text}})
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	hash, err := SkillHash(os.DirFS(dir))
	if err != nil {
		t.Fatal(err)
	}
	st := &ghState{commitHex: commit, tar: tarData}
	srv := st.serve(t)
	defer srv.Close()
	m := newFakeMachine(t)
	m.write(filepath.Join(m.home, "toolbed.yaml"), githubSkillConfig())
	m.write(filepath.Join(m.home, "toolbed.lock"), "version: 1\ntools:\n  humanizer:\n    skills:\n      humanizer: {sha256: \""+hash+"\", commit: "+commit+"}\n")
	rep, err := m.open(Options{GitHubAPI: srv.URL, HTTPClient: srv.Client()}).Sync(t.Context(), SyncOptions{})
	if err != nil {
		t.Fatal(err)
	}
	r := findSkillResult(t, rep, "humanizer")
	if r.Action != SkillSame || rep.LockChanged {
		t.Fatalf("result = %+v, lock changed %v", r, rep.LockChanged)
	}
	if commits, tarballs := st.counts(); commits != 0 || tarballs != 1 {
		t.Fatalf("commits %d, tarballs %d; want no commit call", commits, tarballs)
	}
}

func TestSyncGitHubHashDiffers(t *testing.T) {
	t.Parallel()
	commit := strings.Repeat("ef", 20)
	tarData := makeTar(t, []tarFile{{name: "owner-repo-x/skills/humanizer/SKILL.md", body: "# New\n"}})
	st := &ghState{commitHex: commit, tar: tarData}
	srv := st.serve(t)
	defer srv.Close()
	m := newFakeMachine(t)
	m.write(filepath.Join(m.home, "toolbed.yaml"), githubSkillConfig())
	oldDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(oldDir, "SKILL.md"), []byte("# Old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	oldHash, err := SkillHash(os.DirFS(oldDir))
	if err != nil {
		t.Fatal(err)
	}
	m.write(filepath.Join(m.home, "toolbed.lock"), "version: 1\ntools:\n  humanizer:\n    skills:\n      humanizer: {sha256: \""+oldHash+"\", commit: "+commit+"}\n")
	b := m.open(Options{GitHubAPI: srv.URL, HTTPClient: srv.Client()})
	if err := b.SkillStore().Replace("humanizer", oldDir); err != nil {
		t.Fatal(err)
	}
	rep, err := b.Sync(t.Context(), SyncOptions{})
	if err != nil {
		t.Fatal(err)
	}
	r := findSkillResult(t, rep, "humanizer")
	if r.Action != SkillFailed || r.Err == nil {
		t.Fatalf("result = %+v", r)
	}
	if got := readFile(t, filepath.Join(m.home, "skills", "humanizer", "SKILL.md")); got != "# Old\n" {
		t.Fatalf("store copy = %q, want the locked copy", got)
	}
	if commits, _ := st.counts(); commits != 0 {
		t.Fatalf("commit calls = %d", commits)
	}
}

func TestSyncOwnSkill(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ntools:\n  report-style:\n    skills: own\n")
	storePath := filepath.Join(m.home, "skills", "report-style")
	m.write(filepath.Join(storePath, "SKILL.md"), "# V1\n")
	var events []Event
	b := m.open(Options{Events: func(e Event) { events = append(events, e) }})
	rep, err := b.Sync(t.Context(), SyncOptions{})
	if err != nil {
		t.Fatal(err)
	}
	r1 := findSkillResult(t, rep, "report-style")
	if r1.Action != SkillNew || r1.Kind != SkillOwn {
		t.Fatalf("result = %+v", r1)
	}
	if err := os.WriteFile(filepath.Join(storePath, "SKILL.md"), []byte("# V2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	events = nil
	b2 := m.open(Options{Events: func(e Event) { events = append(events, e) }})
	rep, err = b2.Sync(t.Context(), SyncOptions{})
	if err != nil {
		t.Fatal(err)
	}
	r2 := findSkillResult(t, rep, "report-style")
	if r2.Action != SkillFollowed || !rep.LockChanged || r2.Fresh == r1.Fresh {
		t.Fatalf("result = %+v, lock changed %v", r2, rep.LockChanged)
	}
	lock, err := LoadLock(filepath.Join(m.home, "toolbed.lock"))
	if err != nil {
		t.Fatal(err)
	}
	e, _ := lock.Entry("report-style")
	if e.Skills["report-style"].SHA256 != r2.Fresh {
		t.Fatalf("lock = %+v", e.Skills)
	}
	found := false
	for _, ev := range events {
		if ev.Kind == EventSkillChanged && ev.Tool == "report-style" && strings.Contains(ev.Text, "report-style") {
			found = true
		}
	}
	if !found {
		t.Fatalf("events = %+v, want EventSkillChanged", events)
	}
}

func TestSyncLocalSkill(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	dir := filepath.Join(m.user, "notes", "skills", "grok-notes")
	m.write(filepath.Join(dir, "SKILL.md"), "# Notes\n")
	m.write(filepath.Join(m.home, "toolbed.yaml"),
		"version: 1\ntools:\n  grok-notes:\n    skills:\n      from: \"local:~/notes/skills/grok-notes\"\n")
	rep, err := m.open(Options{}).Sync(t.Context(), SyncOptions{})
	if err != nil {
		t.Fatal(err)
	}
	r := findSkillResult(t, rep, "grok-notes")
	if r.Action != SkillNew || r.Kind != SkillLocal {
		t.Fatalf("result = %+v", r)
	}
	if got := readFile(t, filepath.Join(m.home, "skills", "grok-notes", "SKILL.md")); got != "# Notes\n" {
		t.Fatalf("store copy = %q", got)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("# Notes 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rep, err = m.open(Options{}).Sync(t.Context(), SyncOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if r := findSkillResult(t, rep, "grok-notes"); r.Action != SkillFollowed || !rep.LockChanged {
		t.Fatalf("result = %+v", r)
	}
	m.write(filepath.Join(m.home, "toolbed.yaml"),
		"version: 1\ntools:\n  gone:\n    skills:\n      from: \"local:~/notes/skills/missing\"\n")
	rep, err = m.open(Options{}).Sync(t.Context(), SyncOptions{Parts: []Part{PartSkills}, Tools: []string{"gone"}})
	if err != nil {
		t.Fatal(err)
	}
	if r := findSkillResult(t, rep, "gone"); r.Action != SkillFailed || r.Err == nil {
		t.Fatalf("missing folder result = %+v", r)
	}
}

func TestSyncPartsSkillsOnly(t *testing.T) {
	t.Parallel()
	m, d := newSkillMachine(t)
	d.SkillCLI("mycli", map[string]string{"notes": "# Notes\n"})
	m.write(filepath.Join(m.home, "toolbed.yaml"), commandSkillConfig())
	m.write(filepath.Join(m.home, "toolbed.lock"), skillToolLock)
	m.bin.Program("brew", `echo "$*" >>"$FAKE_DIR/.out/brew.calls"; exit 1`)
	rep, err := m.open(Options{}).Sync(t.Context(), SyncOptions{Parts: []Part{PartSkills}})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Results) != 0 || len(rep.Bin.Linked) != 0 || len(rep.Bin.Stubbed) != 0 {
		t.Fatalf("results = %+v, bin = %+v", rep.Results, rep.Bin)
	}
	if r := findSkillResult(t, rep, "notes"); r.Action != SkillNew {
		t.Fatalf("result = %+v", r)
	}
	if calls := m.out("brew.calls"); calls != "" {
		t.Fatalf("a manager ran: %q", calls)
	}
	if _, err := os.Stat(filepath.Join(m.home, "bin")); !os.IsNotExist(err) {
		t.Fatalf("a skill-only sync wrote bin: %v", err)
	}
}

func TestSyncSkillsDryRun(t *testing.T) {
	t.Parallel()
	m, d := newSkillMachine(t)
	d.SkillCLI("mycli", map[string]string{"notes": "# Notes\n"})
	m.write(filepath.Join(m.home, "toolbed.yaml"), commandSkillConfig())
	m.write(filepath.Join(m.home, "toolbed.lock"), skillToolLock)
	before := snapshotDir(t, m.home)
	rep, err := m.open(Options{}).Sync(t.Context(), SyncOptions{DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Skills) != 1 || rep.Skills[0].Action != SkillSkipped || !containsString(rep.Skills[0].Notes, "dry run") {
		t.Fatalf("results = %+v", rep.Skills)
	}
	after := snapshotDir(t, m.home)
	if !equalMap(before, after) {
		t.Fatalf("a dry run changed files:\n%v\nvs\n%v", before, after)
	}
}

func TestSyncSkillClash(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	dir1 := filepath.Join(m.root, "one", "shared")
	dir2 := filepath.Join(m.root, "two", "shared")
	m.write(filepath.Join(dir1, "SKILL.md"), "# One\n")
	m.write(filepath.Join(dir2, "SKILL.md"), "# Two\n")
	m.write(filepath.Join(m.home, "toolbed.yaml"),
		fmt.Sprintf("version: 1\ntools:\n  first:\n    skills:\n      from: 'local:%s'\n", dir1))
	productPath := m.write(filepath.Join(m.root, "product.yaml"),
		fmt.Sprintf("version: 1\ntools:\n  second:\n    skills:\n      from: 'local:%s'\n", dir2))
	rep, err := m.open(Options{Layers: []LayerFile{{Name: LayerProduct, Label: "Product", Path: productPath}}}).
		Sync(t.Context(), SyncOptions{Parts: []Part{PartSkills}})
	if err != nil {
		t.Fatal(err)
	}
	first := findSkillResult(t, rep, "shared")
	if first.Action != SkillNew || first.Tool != "first" {
		t.Fatalf("first result = %+v", first)
	}
	var clash *SkillResult
	for i := range rep.Skills {
		if rep.Skills[i].Action == SkillFailed {
			clash = &rep.Skills[i]
		}
	}
	if clash == nil || clash.Tool != "second" || !errors.Is(clash.Err, ErrSkillClash) {
		t.Fatalf("clash result = %+v, all %+v", clash, rep.Skills)
	}
}

func newSkillMachine(t *testing.T) (*fakeMachine, *fakebin.Dir) {
	t.Helper()
	m := newFakeMachine(t)
	d := fakebin.New(t)
	m.path = append(m.path, d.Path())
	return m, d
}

func commandSkillConfig() string {
	return `version: 1
tools:
  tool:
    skills: {command: [mycli, skills, --setup, "{dir}"]}
`
}

func githubSkillConfig() string {
	return "version: 1\ntools:\n  humanizer:\n    skills:\n      from: \"github:owner/repo/skills/humanizer\"\n"
}

func findSkillResult(t *testing.T, rep SyncReport, skill string) SkillResult {
	t.Helper()
	for _, r := range rep.Skills {
		if r.Skill == skill {
			return r
		}
	}
	t.Fatalf("no result for skill %q in %+v", skill, rep.Skills)
	return SkillResult{}
}

func containsString(s []string, want string) bool {
	for _, v := range s {
		if v == want {
			return true
		}
	}
	return false
}

func snapshotDir(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		out[rel] = string(data)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func equalMap(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}
