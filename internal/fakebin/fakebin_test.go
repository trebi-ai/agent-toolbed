package fakebin

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestMain(m *testing.M) { Main(m) }

func TestSkillCLI(t *testing.T) {
	d := New(t)
	d.SkillCLI("demo", map[string]string{
		"alpha": "# Alpha\n",
		"beta":  "# Beta\n",
	})
	dir := t.TempDir()
	cmd := exec.CommandContext(t.Context(), filepath.Join(d.Path(), "demo"), "skills", "--setup", dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("skills --setup: %v\n%s", err, out)
	}
	for name, want := range map[string]string{"alpha": "# Alpha\n", "beta": "# Beta\n"} {
		data, err := os.ReadFile(filepath.Join(dir, name, "SKILL.md"))
		if err != nil || string(data) != want {
			t.Fatalf("%s/SKILL.md = %q, %v", name, data, err)
		}
	}
	out, err := exec.CommandContext(t.Context(), filepath.Join(d.Path(), "demo"), "skills", "--json").Output()
	if err != nil || !strings.Contains(string(out), "alpha") || !strings.Contains(string(out), "beta") {
		t.Fatalf("skills --json = %q, %v", out, err)
	}
	err = exec.CommandContext(t.Context(), filepath.Join(d.Path(), "demo"), "other").Run()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 2 {
		t.Fatalf("other call err = %v, want exit 2", err)
	}
}
