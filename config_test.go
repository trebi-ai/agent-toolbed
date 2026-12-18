package toolbed

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/trebi-ai/agent-toolbed/harness"
)

func TestConfigKeepsComments(t *testing.T) {
	t.Parallel()
	in, err := os.ReadFile("testdata/config.in.yaml")
	if err != nil {
		t.Fatal(err)
	}
	p := writeTemp(t, "toolbed.yaml", string(in))
	c, err := LoadConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	if changed, err := c.Add("jq", ToolSpec{}); err != nil || changed {
		t.Fatalf("Add(jq) = %v, %v; want no change", changed, err)
	}
	if _, err := c.Add("sling", ToolSpec{State: &StateSpec{Path: "~/.sling", Skip: []string{"bin", "logs"}}}); err != nil {
		t.Fatal(err)
	}
	if removed, err := c.Remove("rbw"); err != nil || !removed {
		t.Fatalf("Remove(rbw) = %v, %v", removed, err)
	}
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	if got, want := readFile(t, p), readFile(t, "testdata/config.golden.yaml"); got != want {
		t.Fatalf("file =\n%s\nwant\n%s", got, want)
	}
	if _, ok := c.Tools["rbw"]; ok || c.Tools["sling"].State == nil {
		t.Fatalf("Tools = %+v", c.Tools)
	}
}

func TestConfigAddMergesAndCreates(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "toolbed.yaml")
	c, err := LoadConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"gh", "jq"} {
		if _, err := c.Add(n, ToolSpec{}); err != nil {
			t.Fatal(err)
		}
	}
	if changed, err := c.Add("gh", ToolSpec{From: "aqua:cli/cli"}); err != nil || !changed {
		t.Fatalf("Add(gh, from) = %v, %v", changed, err)
	}
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	want := "version: 1\ntools:\n  gh:\n    from: aqua:cli/cli\n  jq:\n"
	if got := readFile(t, p); got != want {
		t.Fatalf("file =\n%s\nwant\n%s", got, want)
	}
	for _, n := range []string{"a/b", "@a/b/c", "@/b", "@a/", "a@b/c"} {
		if _, err := c.Add(n, ToolSpec{}); !errors.Is(err, ErrInvalid) {
			t.Fatalf("Add(%q): err = %v, want ErrInvalid", n, err)
		}
	}
}

func TestConfigScopedName(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "toolbed.yaml")
	c, err := LoadConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Add("@anthropic-ai/claude-code", ToolSpec{}); err != nil {
		t.Fatal(err)
	}
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	again, err := LoadConfig(p)
	if err != nil {
		t.Fatalf("load again: %v\n%s", err, readFile(t, p))
	}
	if _, ok := again.Tools["@anthropic-ai/claude-code"]; !ok {
		t.Fatalf("Tools = %+v", again.Tools)
	}
}

func TestConfigStateForms(t *testing.T) {
	t.Parallel()
	short := writeTemp(t, "a.yaml", "version: 1\ntools:\n  sling:\n    state: ~/.sling\n")
	long := writeTemp(t, "b.yaml", "version: 1\ntools:\n  sling:\n    state: {path: ~/.sling}\n")
	a, err := LoadConfig(short)
	if err != nil {
		t.Fatal(err)
	}
	b, err := LoadConfig(long)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(a.Tools["sling"].State, b.Tools["sling"].State) || a.Tools["sling"].State.Path != "~/.sling" {
		t.Fatalf("short %+v, long %+v", a.Tools["sling"].State, b.Tools["sling"].State)
	}
	if _, err := a.Add("himalaya", ToolSpec{State: &StateSpec{Path: "~/Library/Application Support/himalaya"}}); err != nil {
		t.Fatal(err)
	}
	if text, _ := a.Bytes(); !strings.Contains(string(text), "state: ~/Library/Application Support/himalaya\n") {
		t.Fatalf("the path lost its ~:\n%s", text)
	}
}

func TestConfigRejects(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, text, line string
	}{
		{"version 2", "version: 2\n", "line 1"},
		{"version_match patch", "version: 1\nversion_match: patch\n", "line 2"},
		{"projects", "version: 1\nprojects: {}\n", "line 2"},
		{"from brew", "version: 1\ntools:\n  x:\n    from: brew:x\n", "line 4"},
		{"name with a slash", "version: 1\ntools:\n  a/b:\n", "line 3"},
		{"unknown tool key", "version: 1\ntools:\n  x:\n    path: /usr/bin/x\n", "line 4"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := LoadConfig(writeTemp(t, "toolbed.yaml", tt.text))
			if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), tt.line) {
				t.Fatalf("err = %v, want ErrInvalid at %s", err, tt.line)
			}
		})
	}
	_, err := LoadConfig(writeTemp(t, "toolbed.yaml", "version: 1\nprojects: {}\n"))
	if !strings.Contains(err.Error(), RepoFileName) {
		t.Fatalf("projects: the error does not name the repository file: %v", err)
	}
}

func TestConfigSaveNoChange(t *testing.T) {
	t.Parallel()
	p := writeTemp(t, "toolbed.yaml", "version: 1\ntools:\n  jq:\n")
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(p, old, old); err != nil {
		t.Fatal(err)
	}
	c, err := LoadConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Add("jq", ToolSpec{}); err != nil {
		t.Fatal(err)
	}
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if !st.ModTime().Equal(old) {
		t.Fatalf("mtime = %v, want %v", st.ModTime(), old)
	}
}

func TestDecodeToolSkills(t *testing.T) {
	t.Parallel()
	good := map[string]SkillSpec{
		"own":     {From: SkillSource("own")},
		"command": {Command: []string{"slack-cli", "skills", "--setup", "{dir}"}},
		"git":     {From: "github:owner/repo/skills/x"},
		"local":   {From: "local:~/notes/skills/x"},
	}
	for name, want := range good {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			text := "version: 1\ntools:\n  x:\n    skills: "
			switch name {
			case "own":
				text += "own\n"
			case "command":
				text += "{command: [slack-cli, skills, --setup, \"{dir}\"]}\n"
			case "git":
				text += "{from: \"github:owner/repo/skills/x\"}\n"
			case "local":
				text += "{from: \"local:~/notes/skills/x\"}\n"
			}
			p := writeTemp(t, "toolbed.yaml", text)
			c, err := LoadConfig(p)
			if err != nil {
				t.Fatal(err)
			}
			if got := c.Tools["x"].Skills; got == nil || !reflect.DeepEqual(*got, want) {
				t.Fatalf("skills = %+v, want %+v", got, want)
			}
		})
	}
	p := writeTemp(t, "toolbed.yaml", "version: 1\ntools:\n  x:\n    skills:\n      command: [cli, skills]\n")
	_, err := LoadConfig(p)
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), p) || !strings.Contains(err.Error(), "line 5") {
		t.Fatalf("err = %v, want ErrInvalid with the file and line", err)
	}
}

func TestConfigSetSkill(t *testing.T) {
	t.Parallel()
	in := `# top
version: 1

tools:
  # json
  jq:
  slack-cli:
    from: github:owner/repo
`
	p := writeTemp(t, "toolbed.yaml", in)
	c, err := LoadConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	set := []struct {
		tool string
		spec SkillSpec
	}{
		{"jq", SkillSpec{Command: []string{"jq", "skills", "--setup", "{dir}"}}},
		{"slack-cli", SkillSpec{From: "github:owner/repo/skills/slack-cli"}},
		{"report", SkillSpec{From: "local:~/notes/skills/report", Harnesses: []harness.ID{"grok"}}},
	}
	for _, s := range set {
		changed, err := c.SetSkill(s.tool, s.spec)
		if err != nil || !changed {
			t.Fatalf("SetSkill(%s) = %v, %v", s.tool, changed, err)
		}
	}
	if changed, err := c.SetSkill("jq", set[0].spec); err != nil || changed {
		t.Fatalf("SetSkill same = %v, %v", changed, err)
	}
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	golden := "testdata/setskill.yaml"
	if *update {
		if err := os.WriteFile(golden, []byte(readFile(t, p)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if got, want := readFile(t, p), readFile(t, golden); got != want {
		t.Fatalf("file =\n%s\nwant\n%s", got, want)
	}
	if _, err := c.SetSkill("bad/name", SkillSpec{From: SkillSource("own")}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad name: %v", err)
	}
	if _, err := c.SetSkill("jq", SkillSpec{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty spec: %v", err)
	}
}

func TestConfigRemoveSkill(t *testing.T) {
	t.Parallel()
	in := `version: 1
tools:
  jq:
    skills: {command: [jq, skills, --setup, "{dir}"]}
  gh:
    from: aqua:cli/cli
    skills: own
  rbw:
    skills: own
`
	p := writeTemp(t, "toolbed.yaml", in)
	c, err := LoadConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"jq", "gh", "rbw"} {
		if changed, err := c.RemoveSkill(n); err != nil || !changed {
			t.Fatalf("RemoveSkill(%s) = %v, %v", n, changed, err)
		}
	}
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	if changed, err := c.RemoveSkill("rbw"); err != nil || changed {
		t.Fatalf("RemoveSkill again = %v, %v", changed, err)
	}
	if changed, err := c.RemoveSkill("nope"); err != nil || changed {
		t.Fatalf("RemoveSkill missing = %v, %v", changed, err)
	}
	want := `version: 1
tools:
  jq:
  gh:
    from: aqua:cli/cli
  rbw:
`
	if got := readFile(t, p); got != want {
		t.Fatalf("file =\n%s\nwant\n%s", got, want)
	}
	if _, err := c.Add("jq", ToolSpec{}); err != nil {
		t.Fatal(err)
	}
}

func TestHasCommands(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		tool string
		spec ToolSpec
		want bool
	}{
		{"from", "x", ToolSpec{From: "cargo:x"}, true},
		{"bins", "x", ToolSpec{Bins: []string{"x"}}, true},
		{"state", "x", ToolSpec{State: &StateSpec{Path: "~/x"}}, true},
		{"command of the tool", "x", ToolSpec{Skills: &SkillSpec{Command: []string{"x", "skills", "--setup", "{dir}"}}}, true},
		{"command of another tool", "x", ToolSpec{Skills: &SkillSpec{Command: []string{"y", "skills", "--setup", "{dir}"}}}, false},
		{"own", "x", ToolSpec{Skills: &SkillSpec{From: SkillSource("own")}}, false},
		{"no parts", "x", ToolSpec{}, true},
	}
	for _, tt := range tests {
		if got := tt.spec.HasCommands(tt.tool); got != tt.want {
			t.Errorf("%s: HasCommands = %v, want %v", tt.name, got, tt.want)
		}
	}
}

// writeTemp writes text to a new file in a temporary folder.
func writeTemp(t *testing.T, name, text string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
