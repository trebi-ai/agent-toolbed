package sessionlog

import (
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/trebi-ai/agent-toolbed/internal/fakebin"
	"github.com/trebi-ai/agent-wire/shellcmd"
)

var update = flag.Bool("update", false, "write the golden files again")

func TestMain(m *testing.M) { fakebin.Main(m) }

func TestClaudeReadsBashToolUse(t *testing.T) {
	t.Parallel()
	root := copyTree(t, "testdata/claude")
	calls, st := readAll(t, []Root{{Label: "claude", Kind: KindClaude, Path: root}}, time.Time{})
	if len(calls) != 3 || st.Files != 2 || st.Sessions != 1 || st.Calls != 3 {
		t.Fatalf("calls %q, stats %+v", scripts(calls), st)
	}
	want := Call{Label: "claude", Kind: KindClaude, Session: "s1", Origin: "cli", Dir: "/w/alpha",
		Time: time.Date(2026, 11, 20, 10, 0, 1, 0, time.UTC), Script: "jq . a.json | rg x"}
	if calls[0] != want {
		t.Fatalf("call = %+v, want %+v", calls[0], want)
	}
}

func TestClaudeSkipsOtherTools(t *testing.T) {
	t.Parallel()
	root := copyTree(t, "testdata/claude")
	calls, _ := readAll(t, []Root{{Label: "claude", Kind: KindClaude, Path: root}}, time.Time{})
	got := scripts(calls)
	if !slices.Equal(got, []string{"jq . a.json | rg x", "gh pr view 1", "just test"}) {
		t.Fatalf("scripts = %q", got)
	}
}

func TestClaudeSubagentUsesParentSession(t *testing.T) {
	t.Parallel()
	root := copyTree(t, "testdata/claude")
	calls, _ := readAll(t, []Root{{Label: "claude", Kind: KindClaude, Path: root}}, time.Time{})
	last := calls[len(calls)-1]
	if last.Script != "just test" || last.Session != "s1" || last.Dir != "/w/beta" {
		t.Fatalf("sub-agent call = %+v", last)
	}
}

func TestClaudeLongLine(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	big := `{"type":"user","message":{"content":"` + strings.Repeat("A", 5<<20) + `"}}` + "\n"
	line := `{"type":"assistant","cwd":"/w","sessionId":"s","message":{"id":"m1","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"jq ."}}]}}` + "\n"
	writeFile(t, filepath.Join(root, "projects", "p", "s.jsonl"), big+line)
	calls, _ := readAll(t, []Root{{Label: "claude", Kind: KindClaude, Path: root}}, time.Time{})
	if len(calls) != 1 || calls[0].Script != "jq ." {
		t.Fatalf("calls = %+v", calls)
	}
}

func TestClaudeBadLine(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	broken := `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"jq` + "\n"
	line := `{"type":"assistant","cwd":"/w","sessionId":"s","message":{"id":"m2","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"rg x"}}]}}` + "\n"
	writeFile(t, filepath.Join(root, "projects", "p", "s.jsonl"), broken+line)
	calls, st := readAll(t, []Root{{Label: "claude", Kind: KindClaude, Path: root}}, time.Time{})
	if len(calls) != 1 || calls[0].Script != "rg x" {
		t.Fatalf("calls %+v, stats %+v", calls, st)
	}
}

func TestCodexExecCommand(t *testing.T) {
	t.Parallel()
	c := codexCalls(t)[0]
	if c.Script != "jq . a.json" || c.Dir != "/w/alpha" || c.Session != "c1" || c.Origin != "codex-tui" || c.Kind != KindCodex {
		t.Fatalf("call = %+v", c)
	}
}

func TestCodexWorkdirWins(t *testing.T) {
	t.Parallel()
	c := codexCalls(t)[1]
	if c.Script != "rg foo" || c.Dir != "/w/other" {
		t.Fatalf("call = %+v", c)
	}
}

func TestCodexTurnContextChangesDir(t *testing.T) {
	t.Parallel()
	c := codexCalls(t)[2]
	if c.Script != "just build" || c.Dir != "/w/beta" {
		t.Fatalf("call = %+v", c)
	}
}

func TestCodexShellArray(t *testing.T) {
	t.Parallel()
	calls := codexCalls(t)
	if got := scripts(calls[3:]); !slices.Equal(got, []string{"jq . a.json", "ls -la"}) {
		t.Fatalf("scripts = %q", got)
	}
}

func TestCodexIgnoresWriteStdin(t *testing.T) {
	t.Parallel()
	if n := len(codexCalls(t)); n != 5 {
		t.Fatalf("%d calls, want 5", n)
	}
}

func TestReaderSince(t *testing.T) {
	t.Parallel()
	root := copyTree(t, "testdata/claude")
	old := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	sub := filepath.Join(root, "projects", "-w-alpha", "s1", "subagents", "agent-a1.jsonl")
	if err := os.Chtimes(sub, old, old); err != nil {
		t.Fatal(err)
	}
	since := time.Date(2026, 11, 20, 10, 0, 2, 0, time.UTC)
	calls, st := readAll(t, []Root{{Label: "claude", Kind: KindClaude, Path: root}}, since)
	if st.Files != 1 || !slices.Equal(scripts(calls), []string{"gh pr view 1"}) {
		t.Fatalf("calls %q, stats %+v", scripts(calls), st)
	}
}

func TestHistoryBashNoTime(t *testing.T) {
	t.Parallel()
	p := filepath.Join(copyTree(t, "testdata/history"), "bash_history")
	calls, st := readAll(t, []Root{{Label: "shell", Kind: KindBash, Path: p}}, time.Now())
	if got := scripts(calls); !slices.Equal(got, []string{"ls -la", "git status"}) {
		t.Fatalf("scripts = %q", got)
	}
	if !calls[0].Time.IsZero() || calls[0].Session != p || calls[0].Dir != "" {
		t.Fatalf("call = %+v", calls[0])
	}
	if !slices.Equal(st.NoTime, []string{p}) {
		t.Fatalf("no time = %q", st.NoTime)
	}
}

func TestHistoryZshExtended(t *testing.T) {
	t.Parallel()
	p := filepath.Join(copyTree(t, "testdata/history"), "zsh_history")
	calls, _ := readAll(t, []Root{{Label: "shell", Kind: KindZsh, Path: p}}, time.Time{})
	if got := scripts(calls); !slices.Equal(got, []string{"plain line", "jq .", "echo a \nb"}) {
		t.Fatalf("scripts = %q", got)
	}
	if !calls[1].Time.Equal(time.Unix(1764000000, 0)) {
		t.Fatalf("time = %v", calls[1].Time)
	}
}

func TestHistoryFish(t *testing.T) {
	t.Parallel()
	p := filepath.Join(copyTree(t, "testdata/history"), "fish_history")
	calls, st := readAll(t, []Root{{Label: "shell", Kind: KindFish, Path: p}}, time.Time{})
	if got := scripts(calls); !slices.Equal(got, []string{"jq .", "echo a\nb"}) {
		t.Fatalf("scripts = %q", got)
	}
	if !calls[1].Time.Equal(time.Unix(1764000200, 0)) || len(st.NoTime) != 0 {
		t.Fatalf("time = %v, no time %q", calls[1].Time, st.NoTime)
	}
}

// TestHistoryUses pins that a history line and the command parser of
// agent-wire work together.
func TestHistoryUses(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), ".zsh_history")
	writeFile(t, p, ": 1790000000:0;cd app && gh pr view\n")
	calls, _ := readAll(t, []Root{{Label: "shell", Kind: KindZsh, Path: p}}, time.Time{})
	if len(calls) != 1 || calls[0].Script != "cd app && gh pr view" || !calls[0].Time.Equal(time.Unix(1790000000, 0)) {
		t.Fatalf("calls = %+v", calls)
	}
	want := []shellcmd.Use{{Name: "gh", Dir: filepath.Join("/w", "app"), Sub: "pr"}}
	if got := calls[0].Script.Uses("/w"); !slices.Equal(got, want) {
		t.Fatalf("uses = %+v, want %+v", got, want)
	}
}

func TestDefaultRoots(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	for _, d := range []string{".claude", ".codex", ".omp/agent", ".local/share/opencode"} {
		if err := os.MkdirAll(filepath.Join(home, filepath.FromSlash(d)), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, filepath.Join(home, ".local", "share", "opencode", "opencode.db"), "")
	want := []Root{
		{Label: "claude", Kind: KindClaude, Path: filepath.Join(home, ".claude")},
		{Label: "codex", Kind: KindCodex, Path: filepath.Join(home, ".codex")},
		{Label: "omp", Kind: KindOMP, Path: filepath.Join(home, ".omp", "agent")},
		{Label: "opencode", Kind: KindOpenCode, Path: filepath.Join(home, ".local", "share")},
	}
	roots := DefaultRoots(home, Env{})
	if !slices.Equal(roots, want) {
		t.Fatalf("roots = %+v", roots)
	}
	cx := filepath.Join(t.TempDir(), "cx")
	if err := os.MkdirAll(cx, 0o700); err != nil {
		t.Fatal(err)
	}
	roots = DefaultRoots(home, Env{CodexHome: cx})
	if !slices.Equal(roots, []Root{want[0], {Label: "codex", Kind: KindCodex, Path: cx}, want[2], want[3]}) {
		t.Fatalf("env roots = %+v", roots)
	}
}

func TestReaderNoRoots(t *testing.T) {
	t.Parallel()
	_, err := NewReader([]Root{{Label: "claude", Kind: KindClaude, Path: filepath.Join(t.TempDir(), "nope")}}, ReaderOptions{}).
		Read(t.Context(), func(Call) {})
	if !errors.Is(err, ErrNoRoots) {
		t.Fatalf("err = %v", err)
	}
}

func TestReadParity(t *testing.T) {
	t.Parallel()
	claudeRoot := copyTree(t, "testdata/claude")
	claude, _ := readAll(t, []Root{{Label: "claude", Kind: KindClaude, Path: claudeRoot}}, time.Time{})
	codexRoot := copyTree(t, "testdata/codex")
	codex, _ := readAll(t, []Root{{Label: "codex", Kind: KindCodex, Path: codexRoot}}, time.Time{})
	got, err := json.MarshalIndent([]Call{claude[0], claude[1], claude[2], codex[0], codex[1], codex[2], codex[3], codex[4]}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	path := filepath.Join("testdata", "read_parity.json")
	if *update {
		if err := os.WriteFile(path, got, 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatalf("calls differ from golden:\n%s\nwant:\n%s", got, want)
	}
}

func BenchmarkImportScan(b *testing.B) {
	data, err := os.ReadFile(filepath.Join("testdata", "claude", "projects", "-w-alpha", "s1.jsonl"))
	if err != nil {
		b.Fatal(err)
	}
	root := b.TempDir()
	for i := range 200 {
		dir := filepath.Join(root, "projects", "p"+strconv.Itoa(i))
		if err := os.MkdirAll(dir, 0o700); err != nil {
			b.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "s.jsonl"), data, 0o600); err != nil {
			b.Fatal(err)
		}
	}
	roots := []Root{{Label: "claude", Kind: KindClaude, Path: root}}
	b.ResetTimer()
	for b.Loop() {
		var n int
		st, err := NewReader(roots, ReaderOptions{}).Read(b.Context(), func(Call) { n++ })
		if err != nil {
			b.Fatal(err)
		}
		if n == 0 || st.Files != 200 {
			b.Fatalf("calls %d, files %d", n, st.Files)
		}
	}
}

func TestReadOMPOpenCode(t *testing.T) {
	t.Parallel()
	ompRoot := t.TempDir()
	const id = "01a23456-789a-7bcd-8ef0-123456789abc"
	mainData, err := os.ReadFile(filepath.Join("testdata", "omp", "session-v3-19.7.1", "main.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(ompRoot, "sessions", "proj", "2026-12-17T10-00-00_"+id+".jsonl"), string(mainData))
	subData, err := os.ReadFile(filepath.Join("testdata", "omp", "session-v3-19.7.1", "main", "Scout.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(ompRoot, "sessions", "proj", "2026-12-17T10-00-00_"+id, "Scout.jsonl"), string(subData))
	calls, _ := readAll(t, []Root{{Label: "omp", Kind: KindOMP, Path: ompRoot}}, time.Time{})
	if len(calls) != 1 || calls[0].Script != "ls" || calls[0].Session != id || calls[0].Dir != "/work/app" {
		t.Fatalf("omp calls = %+v", calls)
	}

	ocRoot := t.TempDir()
	dbPath := filepath.Join(ocRoot, "opencode", "opencode.db")
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		t.Fatal(err)
	}
	schema, err := os.ReadFile(filepath.Join("testdata", "opencode", "db-v1-1.18.21", "schema.sql"))
	if err != nil {
		t.Fatal(err)
	}
	rows, err := os.ReadFile(filepath.Join("testdata", "opencode", "db-v1-1.18.21", "rows.sql"))
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), string(schema)); err != nil {
		db.Close()
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), string(rows)); err != nil {
		db.Close()
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	calls, _ = readAll(t, []Root{{Label: "opencode", Kind: KindOpenCode, Path: ocRoot}}, time.Time{})
	if got := scripts(calls); !slices.Equal(got, []string{"ls", "sleep 1"}) {
		t.Fatalf("opencode scripts = %q, calls %+v", got, calls)
	}
	for _, c := range calls {
		if c.Session != "ses_v1_main" || c.Dir != "/work/app" {
			t.Fatalf("opencode call = %+v", c)
		}
	}
}

func writeFile(t *testing.T, p, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// copyTree copies a folder of testdata into a temp folder.
func copyTree(t *testing.T, src string) string {
	t.Helper()
	dst := t.TempDir()
	err := filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(src, p) // p is below src
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		out := filepath.Join(dst, rel)
		if err := os.MkdirAll(filepath.Dir(out), 0o700); err != nil {
			return err
		}
		return os.WriteFile(out, data, 0o600)
	})
	if err != nil {
		t.Fatal(err)
	}
	return dst
}

func readAll(t *testing.T, roots []Root, since time.Time) ([]Call, Stats) {
	t.Helper()
	var calls []Call
	st, err := NewReader(roots, ReaderOptions{Since: since, Workers: 2}).Read(t.Context(), func(c Call) { calls = append(calls, c) })
	if err != nil {
		t.Fatal(err)
	}
	slices.SortFunc(calls, func(a, b Call) int { return a.Time.Compare(b.Time) })
	return calls, st
}

func scripts(calls []Call) []string {
	var out []string
	for _, c := range calls {
		out = append(out, string(c.Script))
	}
	return out
}

func codexCalls(t *testing.T) []Call {
	t.Helper()
	root := copyTree(t, "testdata/codex")
	calls, _ := readAll(t, []Root{{Label: "codex", Kind: KindCodex, Path: root}}, time.Time{})
	return calls
}
