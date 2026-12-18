package toolbed

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trebi-ai/agent-toolbed/harness"
)

func TestSession(t *testing.T) {
	t.Parallel()
	m := newVersionMachine(t, map[string]string{"himalaya": "3.0.0"})
	envFile := filepath.Join(t.TempDir(), "claude-env")
	o := SessionOptions{EnvFile: envFile}
	for range 2 {
		rep, err := m.open(Options{}).Session(t.Context(), o)
		if err != nil {
			t.Fatal(err)
		}
		if len(rep.Lines) != 2 || !strings.Contains(rep.Lines[0], "himalaya is 3.0.0") ||
			rep.Lines[1] != "For a missing or changed tool, run `toolbed skills`." {
			t.Fatalf("lines = %q", rep.Lines)
		}
	}
	got := readTestText(t, envFile)
	if strings.Count(got, "export PATH=") != 1 {
		t.Fatalf("env file = %q", got)
	}
}

func TestSessionFallback(t *testing.T) {
	t.Parallel()
	home := NewHome(filepath.Join(t.TempDir(), "home"))
	envFile := filepath.Join(t.TempDir(), "claude-env")
	rep, err := home.SessionFallback(SessionOptions{EnvFile: envFile, Name: "toolbed"})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Lines) != 1 || rep.Lines[0] != "For a missing or changed tool, run `toolbed skills`." {
		t.Fatalf("lines = %q", rep.Lines)
	}
	if got := readTestText(t, envFile); !strings.Contains(got, harness.EnvLine(home.Bin())) {
		t.Fatalf("env file = %q", got)
	}
}

func TestEnvExecPlan(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	b := m.open(Options{})
	text, err := b.Env(t.Context(), EnvOptions{Strict: true})
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(m.home, "bin")
	if !strings.Contains(text, bin) || !strings.Contains(text, "/usr/bin") {
		t.Fatalf("strict env = %q", text)
	}
	plan, err := b.ExecPlan(t.Context(), []string{"sh", "-c", "echo"}, ExecOptions{Strict: true})
	if err != nil {
		t.Fatal(err)
	}
	if plan.Program == "" || len(plan.Env) != 1 || !strings.HasPrefix(plan.Env[0], "PATH="+bin) {
		t.Fatalf("plan = %+v", plan)
	}
	if _, err := b.ExecPlan(t.Context(), []string{"no-such-program-xyz"}, ExecOptions{}); !errors.Is(err, ErrCommandNotFound) {
		t.Fatalf("err = %v", err)
	}
}
