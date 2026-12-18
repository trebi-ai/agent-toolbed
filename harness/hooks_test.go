package harness

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/trebi-ai/agent-toolbed/internal/fileedit"
)

func TestClaudeAddKeepsVisor(t *testing.T) {
	t.Parallel()
	home := setupFile(t, "settings.in.json", ".claude/settings.json")
	h := testHooks(home, nil, HookOptions{Self: []string{"/opt/x/toolbed"}, Tested: map[ID]bool{Claude: true}})
	p := filepath.Join(home, ".claude", "settings.json")
	before, _ := os.ReadFile(p)
	sts, err := h.Add(t.Context(), HookSelect{Harnesses: []ID{Claude}})
	if err != nil || len(sts) != 1 {
		t.Fatalf("Add = %+v, %v", sts, err)
	}
	st := sts[0]
	if st.Error != "" || !st.Changed || st.State != HookInstalled || st.Backup == "" {
		t.Fatalf("Add = %+v", st)
	}
	after, _ := os.ReadFile(p)
	golden(t, "settings.added.json", after)
	if sts, _ := h.Status(t.Context(), HookSelect{Harnesses: []ID{Claude}}); len(sts) != 1 || sts[0].State != HookInstalled {
		t.Fatalf("Status = %+v", sts)
	}
	sts, err = h.Remove(t.Context(), HookSelect{Harnesses: []ID{Claude}})
	if err != nil || len(sts) != 1 || !sts[0].Changed {
		t.Fatalf("Remove = %+v, %v", sts, err)
	}
	if back, _ := os.ReadFile(p); string(back) != string(before) {
		t.Fatalf("Remove does not give the file back:\n%s", back)
	}
	if sts, _ := h.Status(t.Context(), HookSelect{Harnesses: []ID{Claude}}); len(sts) != 1 || sts[0].State != HookMissing {
		t.Fatalf("Status after Remove = %+v", sts)
	}
}

func TestClaudeAddTwice(t *testing.T) {
	t.Parallel()
	home := setupFile(t, "settings.in.json", ".claude/settings.json")
	dir := filepath.Join(home, ".claude")
	h := testHooks(home, nil, HookOptions{Self: []string{"/opt/x/toolbed"}, Tested: map[ID]bool{Claude: false}})
	sts, err := h.Add(t.Context(), HookSelect{Harnesses: []ID{Claude}})
	if err != nil || len(sts) != 1 || sts[0].State != HookUntested {
		t.Fatalf("Add = %+v, %v", sts, err)
	}
	sts, err = h.Add(t.Context(), HookSelect{Harnesses: []ID{Claude}})
	if err != nil || len(sts) != 1 || sts[0].Changed || sts[0].State != HookUntested {
		t.Fatalf("second Add = %+v, %v", sts, err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "settings.json"))
	if n := strings.Count(string(data), hookMarker); n != 1 {
		t.Fatalf("%d handlers", n)
	}
	// A new program path makes the handler outdated, and Add replaces it in
	// place.
	moved := testHooks(home, nil, HookOptions{Self: []string{"/new/toolbed"}, Tested: map[ID]bool{Claude: true}})
	if sts, _ := moved.Status(t.Context(), HookSelect{Harnesses: []ID{Claude}}); len(sts) != 1 || sts[0].State != HookOutdated {
		t.Fatalf("Status = %+v", sts)
	}
	if _, err := moved.Add(t.Context(), HookSelect{Harnesses: []ID{Claude}}); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(filepath.Join(dir, "settings.json"))
	if strings.Count(string(data), hookMarker) != 1 || !strings.Contains(string(data), "/new/toolbed") {
		t.Fatalf("settings =\n%s", data)
	}
	rel := testHooks(home, nil, HookOptions{Self: []string{"toolbed"}, Tested: map[ID]bool{Claude: true}})
	sts, err = rel.Add(t.Context(), HookSelect{Harnesses: []ID{Claude}})
	if err != nil || len(sts) != 1 || sts[0].Error == "" {
		t.Fatalf("a relative program path works: %+v, %v", sts, err)
	}
}

func TestClaudeNewFile(t *testing.T) {
	t.Parallel()
	home := filepath.Join(t.TempDir(), "user")
	h := testHooks(home, nil, HookOptions{Self: []string{"/opt/x/toolbed"}, Tested: map[ID]bool{Claude: true}})
	if _, err := h.Add(t.Context(), HookSelect{Harnesses: []ID{Claude}}); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(home, ".claude", "settings.json"))
	want := `{
  "hooks": {
    "SessionStart": [
      {
        "hooks": [
          {
            "type": "command",
            "timeout": 5,
            "command": ": toolbed-hook=1; if [ -x '/opt/x/toolbed' ]; then '/opt/x/toolbed' hook session claude; else cat >/dev/null; fi"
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
	home := setupFile(t, "config.in.toml", ".codex/config.toml")
	sep := string(os.PathListSeparator)
	env := map[string]string{"PATH": strings.Join([]string{"/usr/bin", "/bin"}, sep)}
	h := testHooks(home, env, HookOptions{Self: []string{"/opt/x/toolbed"}, Bin: "/h/.toolbed/bin", Tested: map[ID]bool{Codex: false}})
	dir := filepath.Join(home, ".codex")
	p := filepath.Join(dir, "config.toml")
	before, _ := os.ReadFile(p)
	sts, err := h.Add(t.Context(), HookSelect{Harnesses: []ID{Codex}})
	if err != nil || len(sts) != 1 || sts[0].Error != "" || !sts[0].Changed || sts[0].State != HookUntested {
		t.Fatalf("Add = %+v, %v", sts, err)
	}
	after, _ := os.ReadFile(p)
	wantPath := strings.Join([]string{"/usr/bin", "/bin", "/h/.toolbed/bin"}, sep)
	want := string(before) + (fileedit.Block{}).Begin() + " managed; remove with `toolbed hook remove`\n" +
		"[shell_environment_policy.set]\nPATH = '" + wantPath + "'\n" + (fileedit.Block{}).End() + "\n"
	if string(after) != want {
		t.Fatalf("config =\n%s\nwant\n%s", after, want)
	}
	if sts, _ := h.Add(t.Context(), HookSelect{Harnesses: []ID{Codex}}); len(sts) != 1 || sts[0].Changed {
		t.Fatal("a second Add changes the file")
	}
	moved := testHooks(home, env, HookOptions{Self: []string{"/opt/x/toolbed"}, Bin: "/other", Tested: map[ID]bool{Codex: true}})
	if sts, _ := moved.Status(t.Context(), HookSelect{Harnesses: []ID{Codex}}); len(sts) != 1 || sts[0].State != HookOutdated {
		t.Fatalf("Status with a new PATH = %+v", sts)
	}
	if _, err := h.Remove(t.Context(), HookSelect{Harnesses: []ID{Codex}}); err != nil {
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
	sts, err = h.Add(t.Context(), HookSelect{Harnesses: []ID{Codex}})
	if err != nil || len(sts) != 1 || !strings.Contains(sts[0].Note, "add by hand") || sts[0].Changed || sts[0].Error == "" {
		t.Fatalf("Add with the table = %+v, %v", sts, err)
	}
	if got, _ := os.ReadFile(p); string(got) != own {
		t.Fatal("Add wrote a file that has the table")
	}
	// An inline policy table cannot get a sub table.
	inline := "shell_environment_policy = { inherit = \"core\" }\n"
	if err := os.WriteFile(p, []byte(inline), 0o600); err != nil {
		t.Fatal(err)
	}
	sts, err = h.Add(t.Context(), HookSelect{Harnesses: []ID{Codex}})
	if err != nil || len(sts) != 1 || sts[0].Error == "" {
		t.Fatalf("Add broke an inline table: %+v, %v", sts, err)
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
	h := testHooks(home, nil, HookOptions{Self: []string{"/opt/x/toolbed"}})
	sts, err := h.Add(t.Context(), HookSelect{Shells: []Shell{Zsh}})
	if err != nil || len(sts) != 1 || sts[0].Error != "" || !sts[0].Changed {
		t.Fatalf("Add = %+v, %v", sts, err)
	}
	if sts, _ := h.Status(t.Context(), HookSelect{Shells: []Shell{Zsh}}); len(sts) != 1 || sts[0].State != HookInstalled {
		t.Fatalf("Status = %+v", sts)
	}
	if sts, _ := h.Add(t.Context(), HookSelect{Shells: []Shell{Zsh}}); len(sts) != 1 || sts[0].Changed {
		t.Fatal("a second Add changes the file")
	}
	sts, err = h.Remove(t.Context(), HookSelect{Shells: []Shell{Zsh}})
	if err != nil || len(sts) != 1 || !sts[0].Changed {
		t.Fatalf("Remove = %+v, %v", sts, err)
	}
	if back, _ := os.ReadFile(rc); string(back) != orig {
		t.Fatalf("after Remove = %q", back)
	}
	if err := os.WriteFile(rc, []byte((fileedit.Block{}).Begin()+"\nx\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sts, err = h.Add(t.Context(), HookSelect{Shells: []Shell{Zsh}})
	if err != nil || len(sts) != 1 || sts[0].Error == "" {
		t.Fatalf("Add edits a broken block: %+v, %v", sts, err)
	}
	if sts, _ := h.Status(t.Context(), HookSelect{Shells: []Shell{Zsh}}); len(sts) != 1 || sts[0].State != HookBroken {
		t.Fatalf("Status = %+v", sts)
	}
}

func TestHooksSelect(t *testing.T) {
	t.Parallel()
	bin := t.TempDir()
	for _, name := range []string{"pwsh", "pwsh.exe"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	newHome := func() (string, map[string]string) {
		home := t.TempDir()
		for _, p := range []string{".bashrc", ".zshrc", ".codex/config.toml", ".claude/settings.json"} {
			if err := os.MkdirAll(filepath.Dir(filepath.Join(home, p)), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(home, p), []byte("x=1\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return home, map[string]string{"SHELL": "/bin/zsh", "PATH": bin}
	}
	home, env := newHome()
	h := testHooks(home, env, HookOptions{Self: []string{"/x/toolbed"}})
	beforeBash, _ := os.ReadFile(filepath.Join(home, ".bashrc"))
	beforeCodex, _ := os.ReadFile(filepath.Join(home, ".codex", "config.toml"))
	if sts, _ := h.Add(t.Context(), HookSelect{}); len(sts) != 1 || sts[0].Target != "zsh" {
		t.Fatalf("Add = %+v", sts)
	}
	if data, _ := os.ReadFile(filepath.Join(home, ".zshrc")); !strings.Contains(string(data), "env --shell zsh") {
		t.Fatalf(".zshrc = %q", data)
	}
	if data, _ := os.ReadFile(filepath.Join(home, ".bashrc")); string(data) != string(beforeBash) {
		t.Fatal("Add touched .bashrc")
	}
	if data, _ := os.ReadFile(filepath.Join(home, ".codex", "config.toml")); string(data) != string(beforeCodex) {
		t.Fatal("Add touched Codex config")
	}
	if sts, _ := h.Status(t.Context(), HookSelect{}); len(sts) != 6 {
		t.Fatalf("Status = %d statuses: %+v", len(sts), sts)
	}

	home2, env2 := newHome()
	h2 := testHooks(home2, env2, HookOptions{Self: []string{"/x/toolbed"}})
	beforeZsh, _ := os.ReadFile(filepath.Join(home2, ".zshrc"))
	if sts, _ := h2.Add(t.Context(), HookSelect{Harnesses: []ID{Codex}}); len(sts) != 1 || sts[0].Target != "codex" {
		t.Fatalf("Codex Add = %+v", sts)
	}
	if data, _ := os.ReadFile(filepath.Join(home2, ".zshrc")); string(data) != string(beforeZsh) {
		t.Fatal("Codex Add touched .zshrc")
	}

	bad := testHooks(t.TempDir(), map[string]string{"SHELL": "/bin/tcsh"}, HookOptions{Self: []string{"/x/toolbed"}})
	if _, err := bad.Add(t.Context(), HookSelect{}); !errors.Is(err, ErrUnknownShell) {
		t.Fatalf("bad $SHELL error = %v", err)
	}
}

func TestHooksSetupUntested(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	for _, p := range []string{".bashrc", ".codex/config.toml"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(home, p)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(home, p), []byte("x=1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	env := map[string]string{"SHELL": "/bin/bash"}
	h := testHooks(home, env, HookOptions{Self: []string{"/x/toolbed"}, Tested: map[ID]bool{Codex: false}})
	setup, err := h.Setup(t.Context(), HookSelect{})
	if err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(home, ".codex", "config.toml")); strings.Contains(string(data), (fileedit.Block{}).Begin()) {
		t.Fatal("Setup added the untested Codex hook")
	}
	if !strings.Contains(strings.Join(setup.Notes, "\n"), "not tested yet") {
		t.Fatalf("notes = %v", setup.Notes)
	}
	setup, err = h.Setup(t.Context(), HookSelect{Harnesses: []ID{Codex}})
	if err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(home, ".codex", "config.toml")); !strings.Contains(string(data), (fileedit.Block{}).Begin()) {
		t.Fatal("Setup with Harnesses did not add Codex")
	}
	found := false
	for _, st := range setup.Statuses {
		if st.Target == "codex" {
			found = true
		}
	}
	if !found {
		t.Fatalf("Setup statuses = %+v", setup.Statuses)
	}
}

func TestHooksDryRun(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	rc := filepath.Join(home, ".bashrc")
	if err := os.WriteFile(rc, []byte("a=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := testHooks(home, map[string]string{"SHELL": "/bin/bash"}, HookOptions{Self: []string{"/x/toolbed"}, DryRun: true})
	sts, err := h.Add(t.Context(), HookSelect{})
	if err != nil || len(sts) != 1 || !sts[0].Changed || sts[0].Backup != "" {
		t.Fatalf("Add = %+v, %v", sts, err)
	}
	if data, _ := os.ReadFile(rc); string(data) != "a=1\n" {
		t.Fatalf(".bashrc = %q", data)
	}
	if _, err := os.Stat(filepath.Join(home, ".toolbed", "backups")); err == nil {
		t.Fatal("a dry run made the backups folder")
	}
}

func TestHooksUserPathFake(t *testing.T) {
	t.Parallel()
	store := newFakeValues()
	old := `C:\Other;`
	store.vals["Path"], store.kinds["Path"] = old, RegExpandSZ
	backups := t.TempDir()
	p := NewUserPath(store, func(string) string { return "" }, func() error { return nil }, backups, fixedNow)
	home := t.TempDir()
	h := testHooks(home, nil, HookOptions{
		GOOS:      "windows",
		Getenv:    func(string) string { return "" },
		Self:      []string{"/x/toolbed"},
		Bin:       testBin,
		Backups:   backups,
		Documents: t.TempDir(),
		UserPath:  store,
	})
	sts, err := h.Add(t.Context(), HookSelect{})
	if err != nil || len(sts) == 0 || sts[0].Target != "user-path" || !sts[0].Changed {
		t.Fatalf("Add = %+v, %v", sts, err)
	}
	if !strings.HasSuffix(store.vals["Path"], ";"+testBin) {
		t.Fatalf("Path = %q", store.vals["Path"])
	}
	if last, err := p.Last(testBin); err != nil || !last {
		t.Fatalf("Last = %v, %v", last, err)
	}
	if _, err := h.RemoveAll(t.Context()); err != nil {
		t.Fatal(err)
	}
	if store.vals["Path"] != old || store.kinds["Path"] != RegExpandSZ {
		t.Fatalf("Path after RemoveAll = %q (%d)", store.vals["Path"], store.kinds["Path"])
	}
}

func TestHookDoctorFindings(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	oldLine := `if [ -x '/old/toolbed' ]; then eval "$('/old/toolbed' env --shell zsh)"; fi`
	block, _ := (fileedit.Block{}).Apply(nil, oldLine)
	if err := os.WriteFile(filepath.Join(home, ".zshrc"), block, 0o600); err != nil {
		t.Fatal(err)
	}
	h := testHooks(home, map[string]string{"SHELL": "/bin/zsh"}, HookOptions{Self: []string{"/opt/x/toolbed"}})
	fs, err := h.DoctorFindings(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var got *HookFinding
	for i := range fs {
		if fs[i].Area == "shell" && strings.HasSuffix(fs[i].Subject, ".zshrc") && fs[i].Problem {
			got = &fs[i]
		}
	}
	if got == nil || got.Fix == "" || !got.Fixable() {
		t.Fatalf("DoctorFindings = %+v", fs)
	}
	if err := got.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	fs, err = h.DoctorFindings(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	ok := false
	for _, f := range fs {
		if f.Area == "shell" && strings.HasSuffix(f.Subject, ".zshrc") && !f.Problem && f.Text == "one block" {
			ok = true
		}
	}
	if !ok {
		t.Fatalf("after fix: %+v", fs)
	}
}

func TestReadSessionInput(t *testing.T) {
	t.Parallel()
	in, err := ReadSessionInput(strings.NewReader(`{"cwd":"/x/y","session_id":"s1"}`))
	if err != nil || in.Cwd != "/x/y" || in.SessionID != "s1" {
		t.Fatalf("ReadSessionInput = %+v, %v", in, err)
	}
	if _, err := ReadSessionInput(strings.NewReader("not json")); err == nil {
		t.Fatal("bad JSON works")
	}
}

func TestAppendEnvLine(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "env")
	line := EnvLine("/h/.toolbed/bin")
	if err := AppendEnvLine(p, line); err != nil {
		t.Fatal(err)
	}
	if err := AppendEnvLine(p, line); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(p)
	if string(data) != line+"\n" {
		t.Fatalf("file = %q", data)
	}
}

func fixedNow() time.Time { return time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC) }

func testHooks(home string, env map[string]string, o HookOptions) *Hooks {
	if env == nil {
		env = map[string]string{}
	}
	o.UserHome = home
	if o.Getenv == nil {
		o.Getenv = func(k string) string { return env[k] }
	}
	if o.GOOS == "" {
		o.GOOS = "darwin"
	}
	if o.Bin == "" {
		o.Bin = filepath.Join(home, ".toolbed", "bin")
	}
	if o.Backups == "" {
		o.Backups = filepath.Join(home, ".toolbed", "backups")
	}
	if o.Now == nil {
		o.Now = fixedNow
	}
	return NewHooks(o)
}

// setupFile gives a temporary user home with the file name copied from
// testdata.
func setupFile(t *testing.T, name, dst string) string {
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
	return home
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
