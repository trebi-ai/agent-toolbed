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
	win := []string{`C:\Users\it's\agent-toolbed.exe`}
	if got := Bash.Line(win); got != `if [ -x '/c/Users/it'\''s/agent-toolbed.exe' ]; then eval "$('/c/Users/it'\''s/agent-toolbed.exe' env --shell bash)"; fi` {
		t.Errorf("bash with a Windows path: %s", got)
	}
	if got := Pwsh.Line(win); got != `if (Test-Path -LiteralPath 'C:\Users\it''s\agent-toolbed.exe') { & 'C:\Users\it''s\agent-toolbed.exe' env --shell pwsh | Out-String | Invoke-Expression }` {
		t.Errorf("pwsh: %s", got)
	}
	if got := Pwsh.Line(nil); got != `if (Get-Command agent-toolbed -ErrorAction SilentlyContinue) { agent-toolbed env --shell pwsh | Out-String | Invoke-Expression }` {
		t.Errorf("pwsh with no self: %s", got)
	}
	// The block does nothing when the program is gone.
	prog := shellProgram(t, Bash)
	if prog == "" {
		t.Skip("no bash on this machine")
	}
	out, stderr := runShell(t, prog, "/usr/bin:/bin", Bash.Line([]string{"/nope/agent-toolbed"})+"; echo ok")
	if out != "ok\n" || stderr != "" {
		t.Errorf("gone: stdout %q, stderr %q", out, stderr)
	}
}

func TestEnvPwsh(t *testing.T) {
	t.Parallel()
	bin := `C:\Users\o'neil\.agent-toolbed\bin`
	got := Pwsh.Env(EnvOptions{Bin: bin, Hint: true, Notices: []string{"it's new"}})
	want := `if (-not (($env:Path -split [IO.Path]::PathSeparator) -contains 'C:\Users\o''neil\.agent-toolbed\bin')) { $env:Path += [IO.Path]::PathSeparator + 'C:\Users\o''neil\.agent-toolbed\bin' }` + "\n" +
		"[Console]::Error.WriteLine('it''s new')\n"
	if got != want {
		t.Errorf("env =\n%s\nwant\n%s", got, want)
	}
	strict := Pwsh.Env(EnvOptions{Bin: `C:\v`, Strict: true, System: WindowsSystemPath(`C:\Windows`)})
	if !strings.HasPrefix(strict, `$env:Path = @('C:\v', 'C:\Windows\System32', 'C:\Windows', `) {
		t.Errorf("strict = %s", strict)
	}
}

func TestEnvBashWindowsForm(t *testing.T) {
	t.Parallel()
	if got := MSYSPath(`C:\Users\u\.agent-toolbed\bin`); got != "/c/Users/u/.agent-toolbed/bin" {
		t.Errorf("MSYSPath = %s", got)
	}
	if got := MSYSPath("/home/u"); got != "/home/u" {
		t.Errorf("a unix path changed: %s", got)
	}
	env := Bash.Env(EnvOptions{Bin: `C:\Users\u\.agent-toolbed\bin`})
	if !strings.Contains(env, `*:'/c/Users/u/.agent-toolbed/bin':*`) {
		t.Errorf("env = %s", env)
	}
}

func TestStrictBaseWindows(t *testing.T) {
	t.Parallel()
	want := []string{`C:\Windows\System32`, `C:\Windows`, `C:\Windows\System32\Wbem`, `C:\Windows\System32\WindowsPowerShell\v1.0`}
	if got := WindowsSystemPath(`C:\Windows`); strings.Join(got, ";") != strings.Join(want, ";") {
		t.Errorf("WindowsSystemPath = %v", got)
	}
	env := Bash.Env(EnvOptions{Bin: `C:\b`, Strict: true, System: want})
	if env != "export PATH='/c/b:/c/Windows/System32:/c/Windows:/c/Windows/System32/Wbem:/c/Windows/System32/WindowsPowerShell/v1.0'\n" {
		t.Errorf("strict = %q", env)
	}
}

func TestPwshProfiles(t *testing.T) {
	t.Parallel()
	yes := func(string) bool { return true }
	no := func(string) bool { return false }
	docs := filepath.Join("D", "Docs")
	got := PwshProfiles("windows", docs, "H", yes)
	if len(got) != 2 || got[0] != filepath.Join(docs, "PowerShell", "profile.ps1") || got[1] != filepath.Join(docs, "WindowsPowerShell", "profile.ps1") {
		t.Errorf("windows with pwsh: %v", got)
	}
	if got := PwshProfiles("windows", docs, "H", no); len(got) != 1 {
		t.Errorf("windows with no pwsh: %v", got)
	}
	if got := PwshProfiles("linux", "", "H", yes); len(got) != 1 || got[0] != filepath.Join("H", ".config", "powershell", "profile.ps1") {
		t.Errorf("linux with pwsh: %v", got)
	}
	if got := PwshProfiles("darwin", "", "H", no); got != nil {
		t.Errorf("darwin with no pwsh: %v", got)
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
	if _, err := Parse("cmd"); err == nil {
		t.Error("cmd parses")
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
