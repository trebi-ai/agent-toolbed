package shell

import (
	"bytes"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trebi-ai/agent-toolbed/internal/fakebin"
)

var update = flag.Bool("update", false, "write the golden files again")

func TestMain(m *testing.M) { fakebin.Main(m) }

func TestEnvText(t *testing.T) {
	t.Parallel()
	o := EnvOptions{
		Bin:     "/home/u/.agent-toolbed/bin",
		Self:    []string{"/opt/homebrew/bin/agent-toolbed"},
		Hint:    true,
		Notices: []string{"agent-toolbed: jq is 1.8.0 here, the lock says 1.7.1. Run: agent-toolbed pin jq (or pin --keep)", "it's a second notice"},
	}
	for _, s := range All() {
		got := s.Env(o)
		golden := filepath.Join("testdata", "env."+string(s)+".golden")
		if *update {
			if err := os.WriteFile(golden, []byte(got), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		want, err := os.ReadFile(golden)
		if err != nil {
			t.Fatal(err)
		}
		if got != string(want) {
			t.Errorf("%s: env =\n%s\nwant\n%s", s, got, want)
		}
		first := strings.SplitN(got, "\n", 2)[0]
		if strings.Contains(first, "$HOME") || strings.Index(first, "$PATH") > strings.LastIndex(first, o.Bin) {
			t.Errorf("%s: the PATH line does not append: %s", s, first)
		}
	}
	strict := Bash.Env(EnvOptions{Bin: "/v", Strict: true})
	if strict != "export PATH='/v:/usr/bin:/bin:/usr/sbin:/sbin'\n" {
		t.Errorf("strict = %q", strict)
	}
}

func TestEnvBashRuns(t *testing.T) {
	t.Parallel()
	bin := "/tmp/a b/.agent-toolbed/bin"
	for _, s := range []Shell{Bash, Zsh} {
		prog := shellProgram(t, s)
		if prog == "" {
			continue
		}
		env := filepath.Join(t.TempDir(), "env.out")
		if err := os.WriteFile(env, []byte(s.Env(EnvOptions{Bin: bin, Hint: true, Notices: []string{"note"}})), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{"/usr/bin:/bin", "/usr/bin:" + bin + ":/bin"} {
			out, stderr := runShell(t, prog, path, `eval "$(cat '`+env+`')"; eval "$(cat '`+env+`')"; printf %s "$PATH"`)
			want := path
			if !strings.Contains(path, bin) {
				want = path + ":" + bin
			}
			if out != want {
				t.Errorf("%s: PATH %q; want %q", s, out, want)
			}
			if stderr != "note\nnote\n" {
				t.Errorf("%s: stderr %q", s, stderr)
			}
		}
	}
}

func TestHintHandlerChains(t *testing.T) {
	t.Parallel()
	self := filepath.Join(t.TempDir(), "agent-toolbed")
	if err := os.WriteFile(self, []byte("#!/bin/sh\necho \"toolbed $1 $2\" >&2\nexit 127\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := map[Shell]string{
		Bash: `command_not_found_handle() { echo "distro $1" >&2; return 127; }`,
		Zsh:  `command_not_found_handler() { echo "distro $1" >&2; return 127; }`,
	}
	for s, def := range old {
		prog := shellProgram(t, s)
		if prog == "" {
			continue
		}
		if v, _ := runShell(t, prog, "/usr/bin:/bin", "echo ${BASH_VERSINFO[0]}"); s == Bash && v < "4" {
			t.Logf("%s is bash %s; bash 3 has no not-found handler", prog, strings.TrimSpace(v))
			continue
		}
		env := s.Env(EnvOptions{Bin: "/b", Self: []string{self}, Hint: true})
		script := def + "\neval " + Bash.quote(env) + "\neval " + Bash.quote(env) + "\nnope-cmd x; echo \"exit $?\""
		out, stderr := runShell(t, prog, "/usr/bin:/bin", script)
		if out != "exit 127\n" || stderr != "toolbed hint nope-cmd\ndistro nope-cmd\n" {
			t.Errorf("%s: stdout %q, stderr %q", s, out, stderr)
		}
		out, stderr = runShell(t, prog, "/usr/bin:/bin", "eval "+Bash.quote(env)+"\nnope-cmd; echo \"exit $?\"")
		if out != "exit 127\n" || !strings.Contains(stderr, "command not found") || !strings.HasSuffix(stderr, "\ntoolbed hint nope-cmd\n") {
			t.Errorf("%s with no old handler: stdout %q, stderr %q", s, out, stderr)
		}
	}
}

func TestLine(t *testing.T) {
	t.Parallel()
	self := []string{"/opt/x/agent-toolbed"}
	tests := map[Shell]string{
		Bash: `if [ -x '/opt/x/agent-toolbed' ]; then eval "$('/opt/x/agent-toolbed' env --shell bash)"; fi`,
		Zsh:  `if [ -x '/opt/x/agent-toolbed' ]; then eval "$('/opt/x/agent-toolbed' env --shell zsh)"; fi`,
		Fish: `if test -x '/opt/x/agent-toolbed'; '/opt/x/agent-toolbed' env --shell fish | source; end`,
	}
	for s, want := range tests {
		if got := s.Line(self); got != want {
			t.Errorf("%s: %s; want %s", s, got, want)
		}
	}
	if got := Bash.Line(nil); got != `if command -v agent-toolbed >/dev/null 2>&1; then eval "$(agent-toolbed env --shell bash)"; fi` {
		t.Errorf("no self: %s", got)
	}
	// The block does nothing when the program is gone.
	if prog := shellProgram(t, Bash); prog != "" {
		out, stderr := runShell(t, prog, "/usr/bin:/bin", Bash.Line([]string{"/nope/agent-toolbed"})+"; echo ok")
		if out != "ok\n" || stderr != "" {
			t.Errorf("gone: stdout %q, stderr %q", out, stderr)
		}
	}
}

func TestParseRCFile(t *testing.T) {
	t.Parallel()
	env := map[string]string{"ZDOTDIR": "/z", "XDG_CONFIG_HOME": "/x"}
	getenv := func(k string) string { return env[k] }
	for in, want := range map[string]string{"/bin/bash": "/h/.bashrc", "-zsh": "/z/.zshrc", "/usr/local/bin/fish": "/x/fish/config.fish"} {
		s, ok := FromEnv(in)
		if !ok || s.RCFile("/h", getenv) != filepath.FromSlash(want) {
			t.Errorf("%s: %s %v", in, s.RCFile("/h", getenv), ok)
		}
	}
	if Zsh.RCFile("/h", nil) != filepath.FromSlash("/h/.zshrc") {
		t.Error("zsh with no ZDOTDIR")
	}
	if _, ok := FromEnv("/bin/tcsh"); ok {
		t.Error("tcsh is not a shell of the list")
	}
	if _, err := Parse("pwsh"); err == nil {
		t.Error("pwsh parses")
	}
}

// shellProgram gives the path of the shell program, or "" when this
// machine does not have it.
func shellProgram(t *testing.T, s Shell) string {
	t.Helper()
	var found []string
	for _, d := range []string{"/opt/homebrew/bin/", "/usr/local/bin/", "/bin/", "/usr/bin/"} {
		if _, err := os.Stat(d + string(s)); err == nil {
			found = append(found, d+string(s))
		}
	}
	for _, p := range found {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	t.Logf("no %s on this machine", s)
	return ""
}

func runShell(t *testing.T, prog, path, script string) (string, string) {
	t.Helper()
	args := []string{"-c", script}
	if strings.HasSuffix(prog, "zsh") {
		args = append([]string{"-f"}, args...)
	}
	cmd := exec.CommandContext(t.Context(), prog, args...)
	cmd.Env = []string{"PATH=" + path, "HOME=" + t.TempDir()}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	_ = cmd.Run() // the script prints its own exit code
	return stdout.String(), stderr.String()
}
