package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/urfave/cli/v3"

	"github.com/trebi-ai/agent-toolbed/agentdoc"
	"github.com/trebi-ai/agent-toolbed/harness"
	"github.com/trebi-ai/agent-toolbed/internal/fakebin"
)

func TestMain(m *testing.M) { fakebin.Main(m) }

// machine is a fake machine with Homebrew jq 1.7.1 and a second jq with
// no manager. run runs the command tree on it.
type machine struct {
	t    *testing.T
	root string
	env  map[string]string
	wd   string
	mise *fakebin.Dir
	bin  *fakebin.Dir
	exec []string
	// stdin is the input of the next run.
	stdin string
	// realExec runs the program of exec as a child.
	realExec bool
	tested   map[string]bool
	// loginGOOS is the system of the login hints; empty is this system.
	loginGOOS string
	// goos, docs and userPath make a Windows machine.
	goos     string
	docs     string
	userPath harness.ValueStore
}

// slingLock is the mise.lock that the fake mise writes.
const slingLock = `lockfile_version = 5

[[tools."github:slingdata-io/sling-cli"]]
version = "1.6.8"
backend = "github:slingdata-io/sling-cli"
` + slingPlatforms

const slingPlatforms = `
[tools."github:slingdata-io/sling-cli"."platforms.macos-arm64"]
checksum = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
url = "https://example.com/sling_darwin_arm64.tar.gz"

[tools."github:slingdata-io/sling-cli"."platforms.macos-x64"]
checksum = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
url = "https://example.com/sling_darwin_amd64.tar.gz"

[tools."github:slingdata-io/sling-cli"."platforms.linux-x64"]
checksum = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
url = "https://example.com/sling_linux_amd64.tar.gz"

[tools."github:slingdata-io/sling-cli"."platforms.linux-arm64"]
checksum = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
url = "https://example.com/sling_linux_arm64.tar.gz"
`

func TestCommandFlags(t *testing.T) {
	t.Parallel()
	root := Command(Options{})
	for _, name := range []string{"json", "yes", "config"} {
		i := slices.IndexFunc(root.Flags, func(f cli.Flag) bool { return slices.Contains(f.Names(), name) })
		if i < 0 {
			t.Fatalf("root has no --%s", name)
		}
		if lf, ok := root.Flags[i].(cli.LocalFlag); ok && lf.IsLocal() {
			t.Fatalf("--%s is local; each command needs it", name)
		}
	}
	writers := []string{"add", "remove", "lock", "sync", "pin", "doctor", "setup", "uninstall", "hook add", "hook remove", "state pack", "state unpack", "import", "export", "trust", "skills undo",
		"instructions import", "instructions set", "instructions scan"}
	var check func(prefix string, cs []*cli.Command)
	check = func(prefix string, cs []*cli.Command) {
		for _, c := range cs {
			name := strings.TrimSpace(prefix + " " + c.Name)
			if len(c.Commands) > 0 {
				check(name, c.Commands)
				continue
			}
			hasDry := slices.ContainsFunc(c.Flags, func(f cli.Flag) bool { return slices.Contains(f.Names(), "dry-run") })
			if slices.Contains(writers, name) != hasDry {
				t.Errorf("%s: --dry-run %v", name, hasDry)
			}
		}
	}
	check("", root.Commands)
}

func TestAddLsWhichRemove(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	steps := []struct {
		args []string
		code int
		want string
	}{
		{[]string{"add", "jq", "--dry-run"}, 0, "--- toolbed.yaml\n+++ toolbed.yaml\n@@ -1,2 +1,3 @@\n version: 1\n tools:\n+  jq:\nlock: jq 1.7.1 (Homebrew)\ndry run: nothing written\n"},
		{[]string{"add", "jq"}, 0, "added jq to toolbed.yaml; lock: jq 1.7.1 (Homebrew)\n"},
		{[]string{"add", "sling", "--from", "github:slingdata-io/sling-cli", "--state", "~/.sling"}, 0,
			"added sling to toolbed.yaml\n✓  sling 1.6.8  github release  exact\n" +
				"! github:slingdata-io/sling-cli is not in a registry; check the source\nbin: 1 linked · 0 stubbed · 0 removed\n"},
		{[]string{"ls"}, 0, "TOOL   VERSION  INSTALLED BY  SOURCE                         STATE     SKILLS  MCP  LOGIN\n" +
			"jq     1.7.1    Homebrew      ?                              -         0       -    -\n" +
			"sling  1.6.8    mise          github:slingdata-io/sling-cli  ~/.sling  0       -    -\n\n" +
			"2 tools · all on this machine\njq has no source for other machines: toolbed add jq --from <source>\n"},
		{[]string{"which", "jq"}, 0, "jq → $TMP/brew/bin/jq 1.7.1 (Homebrew jq, the one copy)\n  linked from $TMP/home/bin/jq\n  declared as jq in toolbed.yaml (yours) · no source\n"},
		{[]string{"which", "nope"}, 0, "nope: not on PATH\n  not declared: it runs in your shell, not in a strict run\n  to add it: toolbed add nope\n"},
		{[]string{"remove", "jq"}, 0, "removed jq from toolbed.yaml; lock: jq removed\n"},
		{[]string{"remove", "jq"}, 1, ""},
	}
	for _, s := range steps {
		code, out, errOut := m.run(s.args...)
		if code != s.code || out != s.want {
			t.Fatalf("%v: code %d, stdout\n%s\nstderr %s\nwant code %d, stdout\n%s", s.args, code, out, errOut, s.code, s.want)
		}
	}
}

func TestExitCodes(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.env["PATH"] += string(os.PathListSeparator) + filepath.Join(m.root, "local/bin")
	tests := []struct {
		args []string
		code int
		err  string
	}{
		{[]string{"add"}, ExitUsage, "want one tool"},
		{[]string{"add", "jq", "--nope"}, ExitUsage, "nope"},
		{[]string{"nocommand"}, ExitUsage, "unknown command"},
		{[]string{"add", "jq", "--from", "brew:jq"}, ExitUsage, "unknown backend"},
		{[]string{"add", "jq"}, ExitUsage, "two copies of jq; run with --yes"},
		{[]string{"add", "jq", "--project-file", "--yes"}, ExitError, "not in a repository"},
	}
	for _, tt := range tests {
		code, _, errOut := m.run(tt.args...)
		if code != tt.code || !strings.Contains(errOut, tt.err) {
			t.Errorf("%v: code %d, stderr %q; want %d, %q", tt.args, code, errOut, tt.code, tt.err)
		}
	}
	if code, out, errOut := m.run("add", "jq", "--yes"); code != 0 || !strings.Contains(out, "lock: jq 1.7.1") {
		t.Fatalf("--yes: code %d, %s %s", code, out, errOut)
	}
}

func TestReadOnly(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.env["TOOLBED_READ_ONLY"] = "1"
	if code, _, errOut := m.run("add", "jq"); code != ExitError || !strings.Contains(errOut, "read-only") {
		t.Fatalf("add: code %d, %s", code, errOut)
	}
	if code, _, errOut := m.run("ls"); code != 0 {
		t.Fatalf("ls: code %d, %s", code, errOut)
	}
	if _, err := os.Stat(filepath.Join(m.root, "home", "toolbed.yaml")); err == nil {
		t.Fatal("read-only mode wrote the config")
	}
}

func TestJSON(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	if code, out, _ := m.run("add", "jq", "--json"); code != 0 || !strings.Contains(out, `"changed": true`) {
		t.Fatalf("add --json: %d %s", code, out)
	}
	if code, out, _ := m.run("ls", "--json"); code != 0 || !strings.Contains(out, `"installed_by": "brew"`) {
		t.Fatalf("ls --json: %d %s", code, out)
	}
	if code, out, _ := m.run("which", "jq", "--json"); code != 0 || !strings.Contains(out, `"status": "present"`) {
		t.Fatalf("which --json: %d %s", code, out)
	}
	if code, out, _ := m.run("version", "--json"); code != 0 || !strings.Contains(out, `"build": "devel"`) {
		t.Fatalf("version --json: %d %s", code, out)
	}
}

func TestUnifiedDiff(t *testing.T) {
	t.Parallel()
	a := []byte("a\nb\nc\nd\ne\nf\ng\nh\ni\nj\n")
	b := []byte("a\nb\nc\nd\nE\nf\ng\nh\ni\nj\nk\n")
	want := "--- f\n+++ f\n@@ -2,9 +2,10 @@\n b\n c\n d\n-e\n+E\n f\n g\n h\n i\n j\n+k\n"
	if got := unifiedDiff("f", a, b); got != want {
		t.Fatalf("diff =\n%s\nwant\n%s", got, want)
	}
	if unifiedDiff("f", a, a) != "" {
		t.Fatal("equal texts give a diff")
	}
}

func TestSyncLockStubHint(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	steps := []struct {
		args []string
		code int
		out  string
		err  string
	}{
		{[]string{"add", "jq"}, 0, "added jq to toolbed.yaml; lock: jq 1.7.1 (Homebrew)\n", ""},
		{[]string{"lock", "--dry-run"}, 0, "✓ lock: jq 1.7.1 system\ndry run: nothing written\n", ""},
		{[]string{"lock", "--platform", "plan9-arm"}, ExitUsage, "", "platform"},
		{[]string{"sync", "--locked"}, 0, "✓  jq 1.7.1  Homebrew  your copy\n", ""},
		{[]string{"add", "sling", "--from", "github:slingdata-io/sling-cli"}, 0, "", ""},
		{[]string{"stub", "sling", "--", "-v", "--json"}, 3, "", ""},
		{[]string{"stub", "--no-run", "sling"}, 0, "", ""},
		{[]string{"add", "nope", "--from", "aqua:x/nope"}, ExitNotFound, "", ""},
		{[]string{"hint", "ffmpeg"}, ExitNotFound, "", "ffmpeg is not in your toolbed. Found: registry (none)\n  toolbed add ffmpeg && toolbed sync\n"},
		{[]string{"stub", "nope"}, ExitNotFound, "", "toolbed: nope is not on this machine: no version in the lock"},
	}
	for _, s := range steps {
		code, out, errOut := m.run(s.args...)
		if code != s.code || (s.out != "" && out != s.out) || !strings.Contains(errOut, s.err) {
			t.Fatalf("%v: code %d, stdout\n%s\nstderr %s\nwant code %d, stdout\n%s\nstderr %q", s.args, code, out, errOut, s.code, s.out, s.err)
		}
	}
	if len(m.exec) != 4 || !strings.HasSuffix(m.exec[0], "/bin/sling") || !slices.Equal(m.exec[1:], []string{"sling", "-v", "--json"}) {
		t.Fatalf("exec = %q", m.exec)
	}
	if code, out, _ := m.run("sync", "--json", "--dry-run"); code != 0 || !strings.Contains(out, `"action": "use_copy"`) {
		t.Fatalf("sync --json: %d %s", code, out)
	}
}

func TestSkillsSetup(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	dir := filepath.Join(t.TempDir(), "skills")
	code, out, errOut := m.run("skills", "--setup", dir)
	if code != 0 {
		t.Fatalf("skills --setup: %d %s %s", code, out, errOut)
	}
	p := filepath.Join(dir, "toolbed", "SKILL.md")
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("skills --setup wrote no file: %v", err)
	}
	if !strings.Contains(out, p) {
		t.Fatalf("stdout = %q; want %q", out, p)
	}
	if entries, err := os.ReadDir(filepath.Join(m.root, "home")); err == nil && len(entries) > 0 {
		t.Fatalf("skills --setup wrote the toolbed home: %v", entries)
	}
}

func TestSkillsExport(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	dir := filepath.Join(t.TempDir(), "skills")
	code, out, errOut := m.run("skills", "--export", dir)
	if code != 0 {
		t.Fatalf("skills --export: %d %s %s", code, out, errOut)
	}
	all, err := agentdoc.List()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range all {
		names := []string{"SKILL.md"}
		for _, f := range s.Files {
			names = append(names, f.Name)
		}
		for _, name := range names {
			p := filepath.Join(dir, s.Name, name)
			if _, err := os.Stat(p); err != nil {
				t.Errorf("skills --export wrote no %s: %v", p, err)
			}
			if !strings.Contains(out, p) {
				t.Errorf("stdout = %q; want %q", out, p)
			}
		}
	}
	if entries, err := os.ReadDir(filepath.Join(m.root, "home")); err == nil && len(entries) > 0 {
		t.Fatalf("skills --export wrote the toolbed home: %v", entries)
	}
}

func TestSkillsFlagErrors(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	dir := t.TempDir()
	usage := "usage: toolbed skills [NAME | NAME/FILE | --setup DIR | --export DIR | --json]"
	tests := []struct {
		args []string
		want string
	}{
		{[]string{"skills", "--setup", dir, "toolbed"}, usage},
		{[]string{"skills", "--setup", dir, "--export", dir}, usage},
		{[]string{"skills", "export", "x"}, "use --export <dir>"},
		{[]string{"skills", "--json", "toolbed"}, usage},
		{[]string{"skills", "commands"}, usage},
	}
	for _, tt := range tests {
		code, _, errOut := m.run(tt.args...)
		if code != ExitUsage || !strings.Contains(errOut, tt.want) {
			t.Errorf("%v: code %d, stderr %q; want code %d and %q", tt.args, code, errOut, ExitUsage, tt.want)
		}
	}
}

func TestSkillsJSON(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	code, out, errOut := m.run("skills", "--json")
	if code != 0 {
		t.Fatalf("skills --json: %d %s %s", code, out, errOut)
	}
	var got []agentdoc.Skill
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("skills --json: %v\n%s", err, out)
	}
	want, err := agentdoc.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(want) || len(got) == 0 || got[0].Name != want[0].Name || got[0].Description != want[0].Description {
		t.Fatalf("skills --json = %+v; want %+v", got, want)
	}
}

func (m *machine) run(args ...string) (int, string, string) {
	m.t.Helper()
	var stdout, stderr bytes.Buffer
	run := func(path string, argv, env []string) (int, error) {
		m.exec = append([]string{path}, argv...)
		return 3, nil
	}
	if m.realExec {
		run = func(path string, argv, env []string) (int, error) {
			c := exec.CommandContext(m.t.Context(), path, argv[1:]...)
			c.Env, c.Stdout, c.Stderr = mergeEnv(os.Environ(), env), &stdout, &stderr
			err := c.Run()
			var ee *exec.ExitError
			if errors.As(err, &ee) {
				return ee.ExitCode(), nil
			}
			return 0, err
		}
	}
	stdin := m.stdin
	m.stdin = ""
	code := Run(m.t.Context(), Options{
		Home:          filepath.Join(m.root, "home"),
		Stdin:         strings.NewReader(stdin),
		harnessTested: m.tested,
		loginGOOS:     m.loginGOOS,
		goos:          m.goos,
		docs:          m.docs,
		userPath:      m.userPath,
		Stdout:        &stdout,
		Stderr:        &stderr,
		Getenv:        func(k string) string { return m.env[k] },
		Getwd:         func() (string, error) { return m.wd, nil },
		Mise:          filepath.Join(m.mise.Path(), "mise"),
		Self:          []string{"/x/toolbed"},
		Exec:          run,
	}, append([]string{"toolbed"}, args...))
	return code, strings.ReplaceAll(stdout.String(), m.root, "$TMP"), stderr.String()
}

func TestAddSkillsFlag(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	code, out, errOut := m.run("add", "jq", "--skills", "own")
	if code != 0 {
		t.Fatalf("add --skills own: code %d, stdout %s, stderr %s", code, out, errOut)
	}
	cfg := readTestFile(t, filepath.Join(m.root, "home", "toolbed.yaml"))
	if !strings.Contains(cfg, "skills: own") {
		t.Fatalf("config =\n%s", cfg)
	}
	if !strings.Contains(out, "skill") {
		t.Fatalf("the printed change has no skill line: %q", out)
	}
	m2 := newMachine(t)
	code, _, errOut = m2.run("add", "jq", "--skills", "setup")
	if code != 0 {
		t.Fatalf("add --skills setup: code %d, %s", code, errOut)
	}
	cfg = readTestFile(t, filepath.Join(m2.root, "home", "toolbed.yaml"))
	if !strings.Contains(cfg, "--setup") || !strings.Contains(cfg, "[jq, skills, --setup,") {
		t.Fatalf("config =\n%s", cfg)
	}
	m3 := newMachine(t)
	code, _, errOut = m3.run("add", "jq", "--skills", "own", "--no-skills")
	if code != ExitUsage || !strings.Contains(errOut, "not both") {
		t.Fatalf("conflicting flags: code %d, %s", code, errOut)
	}
}

func newMachine(t *testing.T) *machine {
	t.Helper()
	bin := fakebin.New(t)
	root := t.TempDir()
	prefix := filepath.Join(root, "brew")
	bin.File("brew.json", `{"formulae":[{"name":"jq","installed":[{"version":"1.7.1"}]}]}`)
	bin.Program("brew", `echo "$*" >>"$FAKE_DIR/.out/brew.argv"; case "$1" in --prefix) echo '`+prefix+`';; info) /bin/cat "$FAKE_DIR/.out/brew.json";; *) exit 1;; esac`)
	for _, p := range []string{filepath.Join(prefix, "Cellar/jq/1.7.1/bin/jq"), filepath.Join(root, "local/bin/jq")} {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(prefix, "bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../Cellar/jq/1.7.1/bin/jq", filepath.Join(prefix, "bin/jq")); err != nil {
		t.Fatal(err)
	}
	mise := fakebin.New(t)
	mise.Mise(slingLock)
	mise.File("cmd.github-slingdata-io-sling-cli", "sling")
	return &machine{t: t, root: root, wd: root, mise: mise, bin: bin, env: map[string]string{
		"HOME": filepath.Join(root, "user"),
		"PATH": strings.Join([]string{bin.Path(), filepath.Join(prefix, "bin")}, string(os.PathListSeparator)),
	}}
}
