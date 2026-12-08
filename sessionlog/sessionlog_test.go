package sessionlog

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trebi-ai/agent-toolbed/internal/fakebin"
)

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
	line := `{"type":"assistant","cwd":"/w","sessionId":"s","message":{"content":[{"type":"tool_use","name":"Bash","input":{"command":"jq ."}}]}}` + "\n"
	writeFile(t, filepath.Join(root, "p", "s.jsonl"), big+line)
	calls, _ := readAll(t, []Root{{Label: "claude", Kind: KindClaude, Path: root}}, time.Time{})
	if len(calls) != 1 || calls[0].Script != "jq ." {
		t.Fatalf("calls = %+v", calls)
	}
}

func TestClaudeBadLine(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	broken := `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","input":{"command":"jq` + "\n"
	line := `{"type":"assistant","cwd":"/w","sessionId":"s","message":{"content":[{"type":"tool_use","name":"Bash","input":{"command":"rg x"}}]}}` + "\n"
	writeFile(t, filepath.Join(root, "p", "s.jsonl"), broken+line)
	calls, st := readAll(t, []Root{{Label: "claude", Kind: KindClaude, Path: root}}, time.Time{})
	if st.BadLines != 1 || len(calls) != 1 || calls[0].Script != "rg x" {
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
	sub := filepath.Join(root, "-w-alpha", "s1", "subagents", "agent-a1.jsonl")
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

func TestDefaultRootsEnv(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	writeFile(t, filepath.Join(home, ".zsh_history"), "ls\n")
	roots := DefaultRoots(home, Env{ClaudeConfigDir: "/c", CodexHome: "/x"})
	want := []Root{
		{Label: "claude", Kind: KindClaude, Path: filepath.Join("/c", "projects")},
		{Label: "codex", Kind: KindCodex, Path: filepath.Join("/x", "sessions")},
		{Label: "shell", Kind: KindZsh, Path: filepath.Join(home, ".zsh_history")},
	}
	if !slices.Equal(roots, want) {
		t.Fatalf("roots = %+v", roots)
	}
	roots = DefaultRoots(home, Env{})
	if roots[0].Path != filepath.Join(home, ".claude", "projects") || roots[1].Path != filepath.Join(home, ".codex", "sessions") {
		t.Fatalf("roots = %+v", roots)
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
