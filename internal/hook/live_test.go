//go:build live

package hook

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/trebi-ai/agent-toolbed/internal/shell"
)

// The live tests start a real harness with its real login. Run them by
// hand only, never in CI:
//
//	AGENT_TOOLBED_LIVE_HOME=$HOME go test -tags live -run Live -v ./internal/hook
//
// AGENT_TOOLBED_LIVE_CLAUDE and AGENT_TOOLBED_LIVE_CODEX give the path of
// a harness program that is not in ~/.local/bin or the Homebrew folder.
//
// They write only in temporary folders: a project settings file for
// Claude, and a copy of the Codex home with a link to its auth file. They
// never change the user settings of a harness.

// TestClaudeLive is step 1 of the spike: the SessionStart hook in a
// project settings file writes PATH to $CLAUDE_ENV_FILE and adds context.
func TestClaudeLive(t *testing.T) {
	home, prog := liveHome(t, "claude")
	scratch := t.TempDir()
	tbHome := filepath.Join(scratch, "tb")
	probe(t, filepath.Join(tbHome, "bin"))
	self := buildSelf(t, scratch)
	ed := shell.NewEditor(filepath.Join(scratch, "backups"), scratch, nil)
	c := NewClaude(filepath.Join(scratch, ".claude"), []string{self, "--home", tbHome}, ed, true)
	if _, err := c.Add(t.Context()); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), prog, "-p",
		"Run the command toolbed-probe with the Bash tool and give its output. Then quote the line of your context that names `agent-toolbed skills`, if there is one.",
		"--allowedTools", "Bash")
	cmd.Dir = scratch
	cmd.Env = []string{"HOME=" + home, "PATH=" + filepath.Dir(prog) + ":/usr/bin:/bin", "USER=" + os.Getenv("USER"), "TERM=dumb"}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	done := time.AfterFunc(3*time.Minute, func() { _ = cmd.Process.Kill() }) // a stuck session ends the test
	err := cmd.Run()
	done.Stop()
	t.Logf("claude: %s", out.String())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "PROBE-OK") {
		t.Error("the Bash tool does not find toolbed-probe: $CLAUDE_ENV_FILE did not set PATH")
	}
	if !strings.Contains(out.String(), "skills") {
		t.Error("the session context has no skills line")
	}
}

// TestCodexLive is step 2 of the spike: the block in config.toml sets PATH
// for the shell tool of Codex, with the folder last.
func TestCodexLive(t *testing.T) {
	home, prog := liveHome(t, "codex")
	codexHome := filepath.Join(t.TempDir(), "codex")
	bin := filepath.Join(t.TempDir(), "bin")
	probe(t, bin)
	if err := os.MkdirAll(codexHome, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(home, ".codex", "auth.json"), filepath.Join(codexHome, "auth.json")); err != nil {
		t.Fatal(err)
	}
	ed := shell.NewEditor(filepath.Join(t.TempDir(), "backups"), home, nil)
	c := NewCodex(codexHome, "/usr/bin:/bin:"+bin, ed, true)
	if _, err := c.Add(t.Context()); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), prog, "exec", "--skip-git-repo-check",
		"Run the command toolbed-probe, then run: echo \"$PATH\". Give both outputs.")
	cmd.Dir = t.TempDir()
	cmd.Env = []string{"HOME=" + home, "CODEX_HOME=" + codexHome, "PATH=/usr/bin:/bin", "USER=" + os.Getenv("USER"), "TERM=dumb"}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	done := time.AfterFunc(3*time.Minute, func() { _ = cmd.Process.Kill() }) // a stuck session ends the test
	err := cmd.Run()
	done.Stop()
	t.Logf("codex: %s", out.String())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "PROBE-OK") {
		t.Error("the shell tool does not find toolbed-probe")
	}
	if !strings.Contains(out.String(), "/bin:"+bin) {
		t.Error("the folder is not last on PATH")
	}
}

func fileOK(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// liveHome gives the real user home, or skips the test.
func liveHome(t *testing.T, harness string) (string, string) {
	t.Helper()
	home := os.Getenv("AGENT_TOOLBED_LIVE_HOME")
	if home == "" {
		t.Skip("set AGENT_TOOLBED_LIVE_HOME to the real user home to start a real harness")
	}
	for _, k := range []string{"HTTPS_PROXY", "HTTP_PROXY"} {
		t.Setenv(k, "") // fakebin.Main sets a dead proxy
	}
	prog := os.Getenv("AGENT_TOOLBED_LIVE_" + strings.ToUpper(harness))
	for _, d := range []string{filepath.Join(home, ".local", "bin"), "/opt/homebrew/bin", "/usr/local/bin"} {
		if p := filepath.Join(d, harness); prog == "" && fileOK(p) {
			prog = p
		}
	}
	if prog == "" {
		t.Skipf("no %s program", harness)
	}
	return home, prog
}

// probe makes <dir>/toolbed-probe, which prints PROBE-OK.
func probe(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "toolbed-probe"), []byte("#!/bin/sh\necho PROBE-OK\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

// buildSelf builds the agent-toolbed binary into dir.
func buildSelf(t *testing.T, dir string) string {
	t.Helper()
	out := filepath.Join(dir, "agent-toolbed")
	goProg := filepath.Join(runtime.GOROOT(), "bin", "go") //nolint:staticcheck // the test PATH is empty; the root of this toolchain has go
	cmd := exec.CommandContext(t.Context(), goProg, "build", "-o", out, "../../cmd/agent-toolbed")
	cmd.Env = append(os.Environ(), "GOWORK=off")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, b)
	}
	return out
}
