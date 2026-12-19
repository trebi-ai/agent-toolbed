package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/trebi-ai/agent-toolbed/agentdoc"
	"github.com/trebi-ai/agent-toolbed/internal/fileedit"
)

// codeWord finds a command word in a code span or a code line.
var codeWord = regexp.MustCompile(`toolbed ([a-z][a-z-]*)`)

func TestEnvCommand(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	mismatchHome(t, m)
	bin := "$TMP/home/bin"
	code, out, errOut := m.run("env", "--shell", "bash")
	if code != 0 || !strings.HasPrefix(out, `case ":$PATH:" in *:'`+bin+`':*)`) || !strings.Contains(out, "command_not_found_handle()") {
		t.Fatalf("env: %d\n%s\n%s", code, out, errOut)
	}
	if !strings.Contains(out, "jq is 1.7.1 here, the lock says 1.6.0") {
		t.Fatalf("env has no notice:\n%s", out)
	}
	if _, out, _ = m.run("env", "--shell", "bash"); strings.Contains(out, "jq is 1.7.1") {
		t.Fatalf("a second shell shows the notice again:\n%s", out)
	}
	if _, out, _ = m.run("env", "--claude"); out != `export PATH="$PATH:`+bin+`"`+"\n" {
		t.Fatalf("env --claude = %q", out)
	}
	if _, out, _ = m.run("env", "--shell", "zsh", "--strict"); out != "export PATH='"+bin+":/usr/bin:/bin:/usr/sbin:/sbin'\n" {
		t.Fatalf("env --strict = %q", out)
	}
	m.env["SHELL"] = "/usr/bin/fish"
	if _, out, _ = m.run("env"); !strings.HasPrefix(out, "contains -- '"+bin+"' $PATH; or set -gx PATH $PATH '"+bin+"'") {
		t.Fatalf("env for fish = %q", out)
	}
	if code, _, _ = m.run("env", "--shell", "tcsh"); code != ExitUsage {
		t.Fatalf("env --shell tcsh: %d", code)
	}
	// A config that does not parse still gives the PATH line.
	writeTestFile(t, filepath.Join(m.root, "home", "toolbed.yaml"), "tools: [")
	if code, out, errOut = m.run("env", "--shell", "bash"); code != 0 || !strings.Contains(out, "export PATH=") || errOut == "" {
		t.Fatalf("env with a bad config: %d %q %q", code, out, errOut)
	}
}

func TestExecStrict(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.realExec = true
	writeTestFile(t, filepath.Join(m.root, "home", "toolbed.yaml"), "version: 1\ntools:\n  gh:\n")
	needs := filepath.Join(m.root, "needs.yaml")
	writeTestFile(t, needs, "needs: [jq]\n")
	code, out, errOut := m.run("exec", "--strict", "--needs", needs, "--", "sh", "-c", `echo "$PATH"; ls "${PATH%%:*}"`)
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if code != 0 || len(lines) != 2 {
		t.Fatalf("exec: %d\n%s\n%s", code, out, errOut)
	}
	view := strings.ReplaceAll(strings.SplitN(lines[0], ":", 2)[0], "$TMP", m.root)
	if lines[0] != strings.ReplaceAll(view, m.root, "$TMP")+":/usr/bin:/bin:/usr/sbin:/sbin" || !strings.HasPrefix(view, filepath.Join(m.root, "home", "cache", "views")) {
		t.Fatalf("PATH = %s", lines[0])
	}
	if lines[1] != "jq" {
		t.Fatalf("the view holds %q; want only jq", lines[1])
	}
	if target, err := os.Readlink(filepath.Join(view, "jq")); err != nil || !strings.HasSuffix(target, "/brew/bin/jq") {
		t.Fatalf("jq links to %q, %v", target, err)
	}
	// Not strict: the PATH of the caller, then the bin folder.
	code, out, _ = m.run("exec", "/bin/sh", "-c", `echo "$PATH"`)
	if want := strings.ReplaceAll(m.env["PATH"], m.root, "$TMP") + ":$TMP/home/bin\n"; code != 0 || out != want {
		t.Fatalf("exec: %d %q; want %q", code, out, want)
	}
	if code, _, errOut = m.run("exec", "--", "nope-cmd"); code != ExitNotFound || !strings.Contains(errOut, "not found") {
		t.Fatalf("exec nope: %d %s", code, errOut)
	}
}

func TestExecExitCode(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.realExec = true
	if code, _, errOut := m.run("exec", "--", "/bin/sh", "-c", "exit 7"); code != 7 {
		t.Fatalf("exec: %d %s", code, errOut)
	}
	if code, _, _ := m.run("exec"); code != ExitUsage {
		t.Fatalf("exec with no command: %d", code)
	}
}

func TestSetupIdempotent(t *testing.T) {
	t.Parallel()
	m := hookMachine(t)
	m.tested = map[string]bool{"claude": true}
	user := m.env["HOME"]
	var bins []string
	for i := range 2 {
		code, out, errOut := m.run("setup", "--yes")
		if code != 0 {
			t.Fatalf("setup %d: %d\n%s\n%s", i, code, out, errOut)
		}
		if i == 0 && !strings.Contains(out, "Shell     ✓ ~/.bashrc: block added at the end. Your copies stay first.\n") {
			t.Fatalf("setup output:\n%s", out)
		}
		if !strings.Contains(out, "Codex     · not tested yet; run: toolbed exec -- codex") {
			t.Fatalf("no codex note:\n%s", out)
		}
		des, _ := os.ReadDir(filepath.Join(m.root, "home", "bin"))
		var names []string
		for _, de := range des {
			names = append(names, de.Name())
		}
		if i == 1 && !slices.Equal(names, bins) {
			t.Fatalf("bin %v; first run %v", names, bins)
		}
		bins = names
	}
	if n, _ := (fileedit.Block{}).Count([]byte(readTestFile(t, filepath.Join(user, ".bashrc")))); n != 1 {
		t.Fatalf("%d blocks", n)
	}
	if n := strings.Count(readTestFile(t, filepath.Join(user, ".claude", "settings.json")), "toolbed-hook="); n != 1 {
		t.Fatalf("%d Claude handlers", n)
	}
	if strings.Contains(readTestFile(t, filepath.Join(user, ".codex", "config.toml")), (fileedit.Block{}).Begin()) {
		t.Fatal("setup added the untested Codex entry")
	}
	if code, out, _ := m.run("hook", "status", "--json"); code != 0 || !strings.Contains(out, `"state": "installed"`) {
		t.Fatalf("hook status: %d %s", code, out)
	}
}

func TestSetupUntestedHarness(t *testing.T) {
	t.Parallel()
	m := hookMachine(t)
	m.tested = map[string]bool{"claude": false}
	code, out, _ := m.run("setup", "--yes")
	if code != 0 || !strings.Contains(out, "Claude    · not tested yet; run: toolbed exec -- claude") {
		t.Fatalf("setup: %d\n%s", code, out)
	}
	if strings.Contains(readTestFile(t, filepath.Join(m.env["HOME"], ".claude", "settings.json")), "toolbed") {
		t.Fatal("setup added the untested Claude hook")
	}
	// --harness adds it anyway, with a note.
	code, out, _ = m.run("hook", "add", "--harness", "claude")
	if code != 0 || !strings.Contains(out, "not tested in a live session yet") {
		t.Fatalf("hook add: %d\n%s", code, out)
	}
	if _, out, _ = m.run("hook", "status", "--harness", "claude"); !strings.Contains(out, "untested") {
		t.Fatalf("hook status:\n%s", out)
	}
	if code, out, _ = m.run("setup", "--dry-run", "--harness", "codex"); code != 0 || !strings.Contains(out, "dry run") {
		t.Fatalf("setup --dry-run: %d\n%s", code, out)
	}
	if strings.Contains(readTestFile(t, filepath.Join(m.env["HOME"], ".codex", "config.toml")), (fileedit.Block{}).Begin()) {
		t.Fatal("a dry run wrote the Codex entry")
	}
}

func TestUninstallKeeps(t *testing.T) {
	t.Parallel()
	m := hookMachine(t)
	m.tested = map[string]bool{"claude": true}
	user, home := m.env["HOME"], filepath.Join(m.root, "home")
	before := map[string]string{}
	for _, p := range []string{".bashrc", ".claude/settings.json", ".codex/config.toml"} {
		before[p] = readTestFile(t, filepath.Join(user, p))
	}
	for _, args := range [][]string{{"setup", "--yes"}, {"add", "jq"}, {"hook", "add", "--harness", "codex"}} {
		if code, out, errOut := m.run(args...); code != 0 {
			t.Fatalf("%v: %d\n%s\n%s", args, code, out, errOut)
		}
	}
	writeTestFile(t, filepath.Join(home, "managers", "notes.txt"), "mine\n")
	code, out, errOut := m.run("uninstall")
	if code != 0 || !strings.Contains(out, "✓ hooks removed: ~/.bashrc, ~/.claude/settings.json, ~/.codex/config.toml") {
		t.Fatalf("uninstall: %d\n%s\n%s", code, out, errOut)
	}
	for p, text := range before {
		if got := readTestFile(t, filepath.Join(user, p)); got != text {
			t.Errorf("%s after uninstall = %q; want %q", p, got, text)
		}
	}
	if _, err := os.Stat(filepath.Join(home, "bin")); err == nil {
		t.Fatal("bin stays")
	}
	for _, p := range []string{"toolbed.yaml", "toolbed.lock", "managers/notes.txt"} {
		if _, err := os.Stat(filepath.Join(home, p)); err != nil {
			t.Errorf("%s is gone", p)
		}
	}
	if _, err := os.Stat(filepath.Join(m.root, "brew", "bin", "jq")); err != nil {
		t.Fatal("the brew copy is gone")
	}
	if code, _, _ := m.run("uninstall", "--purge"); code != ExitUsage {
		t.Fatalf("--purge with no terminal and no --yes: %d", code)
	}
	if code, out, _ := m.run("uninstall", "--purge", "--yes"); code != 0 || !strings.Contains(out, "backups") {
		t.Fatalf("--purge: %d\n%s", code, out)
	}
	des, _ := os.ReadDir(home)
	if len(des) != 1 || des[0].Name() != "backups" {
		t.Fatalf("the home after --purge holds %v", des)
	}
	if argv, _ := os.ReadFile(filepath.Join(m.mise.Path(), ".out", "mise.argv")); strings.Contains(string(argv), "uninstall") {
		t.Fatal("mise got an uninstall")
	}
	if argv := readTestFile(t, filepath.Join(m.bin.Path(), ".out", "brew.argv")); strings.Contains(argv, "uninstall") {
		t.Fatalf("brew got an uninstall: %s", argv)
	}
}

func TestSessionHook(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	mismatchHome(t, m)
	envFile := filepath.Join(m.root, "claude-env")
	m.env["CLAUDE_ENV_FILE"] = envFile
	for range 2 {
		m.stdin = `{"session_id":"s1","cwd":"` + m.root + `","source":"startup"}`
		code, out, errOut := m.run("hook", "session", "claude")
		if code != 0 || errOut != "" {
			t.Fatalf("session: %d %q", code, errOut)
		}
		if !strings.Contains(out, "toolbed: jq is 1.7.1 here, the lock says 1.6.0") ||
			!strings.HasSuffix(out, "For a missing or changed tool, run `toolbed skills`.\n") {
			t.Fatalf("session context:\n%s", out)
		}
	}
	want := `export PATH="$PATH:` + filepath.Join(m.root, "home", "bin") + `"` + "\n"
	if got := readTestFile(t, envFile); got != want {
		t.Fatalf("env file = %q; want %q", got, want)
	}
	m.stdin = "not json"
	code, out, errOut := m.run("hook", "session", "claude")
	if code != 0 || strings.Count(errOut, "\n") != 1 || !strings.Contains(out, "skills") {
		t.Fatalf("broken payload: %d %q %q", code, out, errOut)
	}
}

func TestDoctorHooks(t *testing.T) {
	t.Parallel()
	m := hookMachine(t)
	m.env["SHELL"] = "/bin/zsh"
	user := m.env["HOME"]
	two := "export A=1\n" + (fileedit.Block{}).Begin() + "\nx\n" + (fileedit.Block{}).End() + "\n" + (fileedit.Block{}).Begin() + "\ny\n" + (fileedit.Block{}).End() + "\n"
	writeTestFile(t, filepath.Join(user, ".bashrc"), two)
	_, out, _ := m.run("doctor")
	for _, want := range []string{
		"✗ ~/.bashrc: 2 toolbed blocks → toolbed hook add --shell bash",
		"! ~/.zshrc: no toolbed block",
		"Claude        ✗ no hook → toolbed hook add --harness claude",
		"Codex         ! no hook; the hook is not tested yet → toolbed exec -- codex",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("doctor has no %q:\n%s", want, out)
		}
	}
	m.run("doctor", "--fix")
	if n, _ := (fileedit.Block{}).Count([]byte(readTestFile(t, filepath.Join(user, ".bashrc")))); n != 1 {
		t.Fatalf("doctor --fix left %d blocks", n)
	}
}

func TestSkillsNameRealCommands(t *testing.T) {
	t.Parallel()
	root := Command(Options{})
	var b bytes.Buffer
	refs, err := agentdoc.Refs()
	if err != nil {
		t.Fatal(err)
	}
	for _, ref := range refs {
		b.Reset()
		if err := agentdoc.Print(&b, "toolbed", "", []string{ref}); err != nil {
			t.Fatal(err)
		}
		text := b.String()
		var later []string
		for _, l := range strings.Split(text, "\n") {
			if rest, ok := strings.CutPrefix(l, "Not built yet: "); ok {
				for _, w := range regexp.MustCompile("`([a-z-]+)`").FindAllStringSubmatch(rest, -1) {
					later = append(later, w[1])
				}
			}
		}
		for _, code := range codeParts(text) {
			for _, w := range codeWord.FindAllStringSubmatch(code, -1) {
				if root.Command(w[1]) == nil && !slices.Contains(later, w[1]) {
					t.Errorf("%s: `toolbed %s` is not a command and not on the \"Not built yet\" line", ref, w[1])
				}
			}
		}
	}
	dir := t.TempDir()
	if _, err := agentdoc.Setup(dir, "toolbed"); err != nil {
		t.Fatal(err)
	}
	all, err := agentdoc.List()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range all {
		ptr := readTestFile(t, filepath.Join(dir, s.Name, "SKILL.md"))
		for _, line := range strings.Split(ptr, "\n") {
			if !strings.HasPrefix(line, "| ") || strings.HasPrefix(line, "| Task") || strings.HasPrefix(line, "|---") {
				continue
			}
			parts := strings.Split(line, "`")
			if len(parts) < 3 {
				t.Errorf("%s: pointer row has no command: %s", s.Name, line)
				continue
			}
			fields := strings.Fields(parts[1])
			if len(fields) < 2 || fields[0] != "toolbed" || fields[1] != "skills" {
				t.Errorf("%s: pointer command = %q", s.Name, parts[1])
				continue
			}
			ref := strings.Join(fields[2:], " ")
			var b bytes.Buffer
			if ref == "" {
				if err := agentdoc.Print(&b, "toolbed", "", nil); err != nil {
					t.Errorf("%s: pointer row %q: %v", s.Name, parts[1], err)
				}
				continue
			}
			if err := agentdoc.Print(&b, "toolbed", "", []string{ref}); err != nil {
				t.Errorf("%s: pointer row %q: %v", s.Name, parts[1], err)
			}
		}
	}
}

func TestSkillsWriteNothing(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	ro := filepath.Join(m.root, "ro")
	if err := os.MkdirAll(ro, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(ro, 0o700) }) // let the temp folder go
	m.env["HOME"] = ro
	var stdout, stderr bytes.Buffer
	code := Run(t.Context(), Options{Home: filepath.Join(ro, ".toolbed"), Stdout: &stdout, Stderr: &stderr,
		Getenv: func(k string) string { return m.env[k] }}, []string{"toolbed", "skills", "toolbed/MISSING.md"})
	if code != 0 || !strings.HasPrefix(stdout.String(), "# Skill: toolbed (MISSING.md)") {
		t.Fatalf("skills: %d %s %s", code, stdout.String(), stderr.String())
	}
	if des, _ := os.ReadDir(ro); len(des) != 0 {
		t.Fatalf("skills wrote %v", des)
	}
	code = Run(t.Context(), Options{Stdout: &stdout, Stderr: &stderr}, []string{"toolbed", "skills", "nope"})
	if code != ExitUsage || !strings.Contains(stderr.String(), "valid refs") {
		t.Fatalf("skills nope: %d %s", code, stderr.String())
	}
}

// mismatchHome writes a config and a lock where jq 1.6.0 is locked, and the
// fake brew has 1.7.1.
func mismatchHome(t *testing.T, m *machine) {
	t.Helper()
	home := filepath.Join(m.root, "home")
	for p, text := range map[string]string{
		"toolbed.yaml": "version: 1\ntools:\n  jq:\n",
		"toolbed.lock": "version: 1\ntools:\n  jq:\n    version: 1.6.0\n    source: system\n    bins: [jq]\n    system: {brew: jq}\n",
	} {
		writeTestFile(t, filepath.Join(home, p), text)
	}
}

func writeTestFile(t *testing.T, p, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readTestFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// hookMachine is a machine with a bash, a Claude folder with settings, and
// a Codex folder.
func hookMachine(t *testing.T) *machine {
	t.Helper()
	m := newMachine(t)
	m.env["SHELL"] = "/bin/bash"
	user := m.env["HOME"]
	writeTestFile(t, filepath.Join(user, ".bashrc"), "export A=1\n")
	writeTestFile(t, filepath.Join(user, ".claude", "settings.json"), "{\n  \"model\": \"opus\"\n}\n")
	writeTestFile(t, filepath.Join(user, ".codex", "config.toml"), "model = \"x\"\n")
	return m
}

// codeParts gives the code spans and the lines of the code blocks.
func codeParts(text string) []string {
	var out []string
	in := false
	for _, l := range strings.Split(text, "\n") {
		if strings.HasPrefix(l, "```") {
			in = !in
			continue
		}
		if in {
			// A line of output starts with the program name and a colon.
			if !strings.HasPrefix(l, "toolbed:") {
				out = append(out, l)
			}
			continue
		}
		parts := strings.Split(l, "`")
		for i := 1; i < len(parts); i += 2 {
			out = append(out, parts[i])
		}
	}
	return out
}
