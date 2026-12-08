package hook

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/trebi-ai/agent-toolbed/internal/fakebin"
	"github.com/trebi-ai/agent-toolbed/internal/shell"
)

var update = flag.Bool("update", false, "write the golden files again")

func TestMain(m *testing.M) { fakebin.Main(m) }

func TestClaudeAddKeepsVisor(t *testing.T) {
	t.Parallel()
	home, ed := setup(t, "settings.in.json", ".claude/settings.json")
	c := NewClaude(filepath.Join(home, ".claude"), []string{"/opt/x/agent-toolbed"}, ed, true)
	p := filepath.Join(home, ".claude", "settings.json")
	before, _ := os.ReadFile(p)
	st, err := c.Add(t.Context())
	if err != nil || !st.Changed || st.State != StateInstalled || st.Backup == "" {
		t.Fatalf("Add = %+v, %v", st, err)
	}
	after, _ := os.ReadFile(p)
	golden(t, "settings.added.json", after)
	if st, _ := c.Status(t.Context()); st.State != StateInstalled {
		t.Fatalf("Status = %+v", st)
	}
	if st, err := c.Remove(t.Context()); err != nil || !st.Changed {
		t.Fatalf("Remove = %+v, %v", st, err)
	}
	if back, _ := os.ReadFile(p); string(back) != string(before) {
		t.Fatalf("Remove does not give the file back:\n%s", back)
	}
	if st, _ := c.Status(t.Context()); st.State != StateMissing {
		t.Fatalf("Status after Remove = %+v", st)
	}
}

func TestClaudeAddTwice(t *testing.T) {
	t.Parallel()
	home, ed := setup(t, "settings.in.json", ".claude/settings.json")
	dir := filepath.Join(home, ".claude")
	c := NewClaude(dir, []string{"/opt/x/agent-toolbed"}, ed, false)
	if _, err := c.Add(t.Context()); err != nil {
		t.Fatal(err)
	}
	st, err := c.Add(t.Context())
	if err != nil || st.Changed || st.State != StateUntested {
		t.Fatalf("second Add = %+v, %v", st, err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "settings.json"))
	if n := strings.Count(string(data), hookMarker); n != 1 {
		t.Fatalf("%d handlers", n)
	}
	// A new program path makes the handler outdated, and Add replaces it in
	// place.
	moved := NewClaude(dir, []string{"/new/agent-toolbed"}, ed, true)
	if st, _ := moved.Status(t.Context()); st.State != StateOutdated {
		t.Fatalf("Status = %+v", st)
	}
	if _, err := moved.Add(t.Context()); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(filepath.Join(dir, "settings.json"))
	if strings.Count(string(data), hookMarker) != 1 || !strings.Contains(string(data), "/new/agent-toolbed") {
		t.Fatalf("settings =\n%s", data)
	}
	if _, err := NewClaude(dir, []string{"agent-toolbed"}, ed, true).Add(t.Context()); err == nil {
		t.Fatal("a relative program path works")
	}
}

func TestClaudeNewFile(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), ".claude")
	ed := shell.NewEditor(filepath.Join(dir, "b"), dir, nil)
	c := NewClaude(dir, []string{"/opt/x/agent-toolbed"}, ed, true)
	if _, err := c.Add(t.Context()); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "settings.json"))
	want := `{
  "hooks": {
    "SessionStart": [
      {
        "hooks": [
          {
            "type": "command",
            "timeout": 5,
            "command": ": agent-toolbed-hook=1; if [ -x '/opt/x/agent-toolbed' ]; then '/opt/x/agent-toolbed' hook session claude; else cat >/dev/null; fi"
          }
        ]
      }
    ]
  }
}
`
	if string(data) != want {
		t.Fatalf("settings =\n%s", data)
	}
}

func TestCodexBlock(t *testing.T) {
	t.Parallel()
	home, ed := setup(t, "config.in.toml", ".codex/config.toml")
	dir := filepath.Join(home, ".codex")
	p := filepath.Join(dir, "config.toml")
	before, _ := os.ReadFile(p)
	c := NewCodex(dir, "/usr/bin:/bin:/h/.agent-toolbed/bin", ed, false)
	st, err := c.Add(t.Context())
	if err != nil || !st.Changed || st.State != StateUntested {
		t.Fatalf("Add = %+v, %v", st, err)
	}
	after, _ := os.ReadFile(p)
	want := string(before) + shell.Begin + " managed; remove with `agent-toolbed hook remove`\n" +
		"[shell_environment_policy.set]\nPATH = '/usr/bin:/bin:/h/.agent-toolbed/bin'\n" + shell.End + "\n"
	if string(after) != want {
		t.Fatalf("config =\n%s\nwant\n%s", after, want)
	}
	if st, _ := c.Add(t.Context()); st.Changed {
		t.Fatal("a second Add changes the file")
	}
	if st, _ := NewCodex(dir, "/other", ed, true).Status(t.Context()); st.State != StateOutdated {
		t.Fatalf("Status with a new PATH = %+v", st)
	}
	if _, err := c.Remove(t.Context()); err != nil {
		t.Fatal(err)
	}
	if back, _ := os.ReadFile(p); string(back) != string(before) {
		t.Fatalf("Remove =\n%s", back)
	}

	// A file that sets the table already gets no write and a note.
	own := string(before) + "\n[shell_environment_policy]\nset = { FOO = \"1\" }\n"
	if err := os.WriteFile(p, []byte(own), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err = c.Add(t.Context())
	if err == nil || !strings.Contains(st.Note, "add by hand") || st.Changed {
		t.Fatalf("Add with the table = %+v, %v", st, err)
	}
	if got, _ := os.ReadFile(p); string(got) != own {
		t.Fatal("Add wrote a file that has the table")
	}
	// An inline policy table cannot get a sub table.
	inline := "shell_environment_policy = { inherit = \"core\" }\n"
	if err := os.WriteFile(p, []byte(inline), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Add(t.Context()); err == nil {
		t.Fatal("Add broke an inline table")
	}
}

func TestShellFileRoundTrip(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	rc := filepath.Join(home, ".zshrc")
	orig := "export A=1\nalias ll='ls -l'"
	if err := os.WriteFile(rc, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}
	ed := shell.NewEditor(filepath.Join(home, "backups"), home, nil)
	f := NewShellFile(shell.Zsh, rc, []string{"/opt/x/agent-toolbed"}, ed)
	if st, err := f.Add(t.Context()); err != nil || !st.Changed {
		t.Fatalf("Add = %+v, %v", st, err)
	}
	if st, _ := f.Status(t.Context()); st.State != StateInstalled {
		t.Fatalf("Status = %+v", st)
	}
	if st, _ := f.Add(t.Context()); st.Changed {
		t.Fatal("a second Add changes the file")
	}
	if st, err := f.Remove(t.Context()); err != nil || !st.Changed {
		t.Fatalf("Remove = %+v, %v", st, err)
	}
	if back, _ := os.ReadFile(rc); string(back) != orig {
		t.Fatalf("after Remove = %q", back)
	}
	if err := os.WriteFile(rc, []byte(shell.Begin+"\nx\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Add(t.Context()); err == nil {
		t.Fatal("Add edits a broken block")
	}
	if st, _ := f.Status(t.Context()); st.State != StateBroken {
		t.Fatalf("Status = %+v", st)
	}
}

// setup gives a temporary user home with the file name copied from
// testdata, and an editor that writes backups in the home.
func setup(t *testing.T, name, dst string) (string, *shell.Editor) {
	t.Helper()
	home := t.TempDir()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(home, dst)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	now := func() time.Time { return time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC) }
	return home, shell.NewEditor(filepath.Join(home, ".agent-toolbed", "backups"), home, now)
}

func golden(t *testing.T, name string, got []byte) {
	t.Helper()
	p := filepath.Join("testdata", name)
	if *update {
		if err := os.WriteFile(p, got, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatalf("%s =\n%s\nwant\n%s", name, got, want)
	}
}
