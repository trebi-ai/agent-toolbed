package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/urfave/cli/v3"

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
}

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
	writers := []string{"add", "remove"}
	for _, c := range root.Commands {
		hasDry := slices.ContainsFunc(c.Flags, func(f cli.Flag) bool { return slices.Contains(f.Names(), "dry-run") })
		if slices.Contains(writers, c.Name) != hasDry {
			t.Errorf("%s: --dry-run %v", c.Name, hasDry)
		}
	}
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
			"added sling to toolbed.yaml\n  not on this machine: run `agent-toolbed sync`\n"},
		{[]string{"ls"}, 0, "TOOL   VERSION  INSTALLED BY         SOURCE                         STATE\n" +
			"jq     1.7.1    Homebrew             ?                              -\n" +
			"sling  -        not on this machine  github:slingdata-io/sling-cli  ~/.sling\n\n" +
			"2 tools · 1 on this machine\njq has no source for other machines: agent-toolbed add jq --from <source>\n"},
		{[]string{"which", "jq"}, 0, "jq → $TMP/brew/bin/jq 1.7.1 (Homebrew jq, the one copy)\n  declared as jq in toolbed.yaml (yours) · no source\n"},
		{[]string{"which", "nope"}, 0, "nope: not on PATH\n  not declared: it runs in your shell, not in a strict run\n  to add it: agent-toolbed add nope\n"},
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
	m.env["AGENT_TOOLBED_READ_ONLY"] = "1"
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

func newMachine(t *testing.T) *machine {
	t.Helper()
	bin := fakebin.New(t)
	root := t.TempDir()
	prefix := filepath.Join(root, "brew")
	bin.File("brew.json", `{"formulae":[{"name":"jq","installed":[{"version":"1.7.1"}]}]}`)
	bin.Program("brew", `case "$1" in --prefix) echo '`+prefix+`';; info) /bin/cat "$FAKE_DIR/.out/brew.json";; *) exit 1;; esac`)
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
	return &machine{t: t, root: root, wd: root, env: map[string]string{
		"HOME": filepath.Join(root, "user"),
		"PATH": strings.Join([]string{bin.Path(), filepath.Join(prefix, "bin")}, string(os.PathListSeparator)),
	}}
}

func (m *machine) run(args ...string) (int, string, string) {
	m.t.Helper()
	var stdout, stderr bytes.Buffer
	code := Run(m.t.Context(), Options{
		Home:   filepath.Join(m.root, "home"),
		Stdin:  strings.NewReader(""),
		Stdout: &stdout,
		Stderr: &stderr,
		Getenv: func(k string) string { return m.env[k] },
		Getwd:  func() (string, error) { return m.wd, nil },
	}, append([]string{"agent-toolbed"}, args...))
	return code, strings.ReplaceAll(stdout.String(), m.root, "$TMP"), stderr.String()
}
