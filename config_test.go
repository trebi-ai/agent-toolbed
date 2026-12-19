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

func TestDecodeInclude(t *testing.T) {
	t.Parallel()
	forms := []struct {
		name string
		text string
		want []Include
	}{
		{"a home path", "version: 1\ninclude: [~/team/research.toolbed.yaml]\n", []Include{"~/team/research.toolbed.yaml"}},
		{"a set", "version: 1\ninclude: [set:web-researcher]\n", []Include{"set:web-researcher"}},
		{"a relative path", "version: 1\ninclude: [../team/toolbed.yaml]\n", []Include{"../team/toolbed.yaml"}},
		{"an absolute path", "version: 1\ninclude: [/etc/toolbed.yaml]\n", []Include{"/etc/toolbed.yaml"}},
		{"more than one", "version: 1\ninclude: [set:web-researcher, ~/team/toolbed.yaml]\n", []Include{"set:web-researcher", "~/team/toolbed.yaml"}},
	}
	for _, tt := range forms {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c, err := LoadConfig(writeTemp(t, "toolbed.yaml", tt.text))
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(c.Include, tt.want) {
				t.Fatalf("Include = %q, want %q", c.Include, tt.want)
			}
		})
	}
	_, err := LoadConfig(writeTemp(t, "toolbed.yaml", "version: 1\ninclude: {a: b}\n"))
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "line 2") {
		t.Fatalf("mapping error = %v, want an invalid error with the line", err)
	}
}

func TestDecodeNeeds(t *testing.T) {
	t.Parallel()
	c, err := LoadConfig(writeTemp(t, "toolbed.yaml", "version: 1\nneeds: [gh, jq]\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(c.Needs, []string{"gh", "jq"}) {
		t.Fatalf("Needs = %q", c.Needs)
	}
	_, err = LoadConfig(writeTemp(t, "toolbed.yaml", "version: 1\nneeds: [Bad Name]\n"))
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "line 2") {
		t.Fatalf("bad name error = %v, want an invalid error with the line", err)
	}
	if _, err = LoadConfig(writeTemp(t, "toolbed.yaml", "version: 1\nneeds: gh\n")); !errors.Is(err, ErrInvalid) {
		t.Fatalf("scalar needs error = %v", err)
	}
}

func TestAddRemoveInclude(t *testing.T) {
	t.Parallel()
	in, err := os.ReadFile("testdata/include.in.yaml")
	if err != nil {
		t.Fatal(err)
	}
	p := writeTemp(t, "toolbed.yaml", string(in))
	c, err := LoadConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	first := Include("~/team/research.toolbed.yaml")
	if changed, err := c.AddInclude(first); err != nil || !changed {
		t.Fatalf("AddInclude(first) = %v, %v", changed, err)
	}
	if changed, err := c.AddInclude(first); err != nil || changed {
		t.Fatalf("second AddInclude = %v, %v; want no change", changed, err)
	}
	if changed, err := c.AddInclude("set:web-researcher"); err != nil || !changed {
		t.Fatalf("AddInclude(set) = %v, %v", changed, err)
	}
	if changed, err := c.RemoveInclude(first); err != nil || !changed {
		t.Fatalf("RemoveInclude = %v, %v", changed, err)
	}
	if changed, err := c.RemoveInclude(first); err != nil || changed {
		t.Fatalf("second RemoveInclude = %v, %v; want no change", changed, err)
	}
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	if got, want := readFile(t, p), readFile(t, "testdata/include.golden.yaml"); got != want {
		t.Fatalf("file =\n%s\nwant\n%s", got, want)
	}
	if !reflect.DeepEqual(c.Include, []Include{"set:web-researcher"}) {
		t.Fatalf("Include = %q", c.Include)
	}
}

func TestConfigSetInstructions(t *testing.T) {
	t.Parallel()
	in := "# Yours. toolbed keeps your comments.\nversion: 1\n\n# The tools of the agent.\ntools:\n  gh:\n"
	p := writeTemp(t, "toolbed.yaml", in)
	c, err := LoadConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	// A new entry goes after version, and the comments stay.
	changed, err := c.SetInstructions(InstructionSpec{From: SkillSource(SkillOwn)})
	if err != nil || !changed {
		t.Fatalf("SetInstructions = %v, %v", changed, err)
	}
	want := "# Yours. toolbed keeps your comments.\nversion: 1\ninstructions: own\n\n# The tools of the agent.\ntools:\n  gh:\n"
	if got := readFile(t, p); got != in {
		t.Fatalf("SetInstructions wrote the file:\n%s", got)
	}
	if data, _ := c.Bytes(); string(data) != want {
		t.Fatalf("bytes =\n%s\nwant\n%s", data, want)
	}
	if c.Instructions == nil || c.Instructions.From != SkillSource(SkillOwn) {
		t.Fatalf("Instructions = %+v", c.Instructions)
	}
	if changed, err = c.SetInstructions(InstructionSpec{From: SkillSource(SkillOwn)}); err != nil || changed {
		t.Fatalf("second SetInstructions = %v, %v; want no change", changed, err)
	}

	// A mapping replaces the entry in place.
	spec := InstructionSpec{From: SkillSource(SkillOwn), Harnesses: []harness.ID{harness.Claude, harness.Codex}}
	if changed, err = c.SetInstructions(spec); err != nil || !changed {
		t.Fatalf("SetInstructions(mapping) = %v, %v", changed, err)
	}
	want = strings.Replace(want, "instructions: own\n", "instructions: {from: own, harnesses: [claude, codex]}\n", 1)
	if data, _ := c.Bytes(); string(data) != want {
		t.Fatalf("bytes =\n%s\nwant\n%s", data, want)
	}
	if !reflect.DeepEqual(*c.Instructions, spec) {
		t.Fatalf("Instructions = %+v, want %+v", c.Instructions, spec)
	}

	// A zero spec removes the entry, and a bad spec changes nothing.
	if changed, err = c.SetInstructions(InstructionSpec{}); err != nil || !changed {
		t.Fatalf("SetInstructions(zero) = %v, %v", changed, err)
	}
	if data, _ := c.Bytes(); string(data) != in {
		t.Fatalf("bytes =\n%s\nwant\n%s", data, in)
	}
	if c.Instructions != nil {
		t.Fatalf("Instructions stays: %+v", c.Instructions)
	}
	if changed, err = c.SetInstructions(InstructionSpec{}); err != nil || changed {
		t.Fatalf("second SetInstructions(zero) = %v, %v; want no change", changed, err)
	}
	for _, bad := range []InstructionSpec{{From: "set:x"}, {Harnesses: []harness.ID{harness.Claude}}, {From: "local:rel"}} {
		if changed, err := c.SetInstructions(bad); !errors.Is(err, ErrInvalid) || changed {
			t.Errorf("SetInstructions(%+v) = %v, %v; want ErrInvalid", bad, changed, err)
		}
	}
	if data, _ := c.Bytes(); string(data) != in {
		t.Fatalf("a bad spec changed the bytes:\n%s", data)
	}

	// With no version line, the entry goes at the end of the file.
	c, err = LoadConfig(filepath.Join(t.TempDir(), "toolbed.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.SetInstructions(spec); err != nil {
		t.Fatal(err)
	}
	if data, _ := c.Bytes(); string(data) != "version: 1\ninstructions: {from: own, harnesses: [claude, codex]}\ntools:\n" {
		t.Fatalf("bytes of a new file =\n%s", data)
	}
}

func TestConfigSetInstructionsFromFile(t *testing.T) {
	t.Parallel()
	// A file that holds the entry in the block style gives the same spec, so
	// a set with that spec changes nothing.
	text := "version: 1\ninstructions:\n  from: own\n  harnesses: [claude]\ntools:\n"
	c, err := LoadConfig(writeTemp(t, "toolbed.yaml", text))
	if err != nil {
		t.Fatal(err)
	}
	spec := InstructionSpec{From: SkillSource(SkillOwn), Harnesses: []harness.ID{harness.Claude}}
	if !reflect.DeepEqual(*c.Instructions, spec) {
		t.Fatalf("Instructions = %+v, want %+v", c.Instructions, spec)
	}
	if changed, err := c.SetInstructions(spec); err != nil || changed {
		t.Fatalf("SetInstructions = %v, %v; want no change", changed, err)
	}
}

func TestIncludeResolve(t *testing.T) {
	t.Parallel()
	fileDir := filepath.Join(t.TempDir(), "dir")
	userHome := filepath.Join(t.TempDir(), "user")
	setsDir := filepath.Join(userHome, ".toolbed", "sets")
	abs := filepath.Join(t.TempDir(), "other", "toolbed.yaml")
	tests := []struct {
		in   Include
		want string
	}{
		{"set:web-researcher", filepath.Join(setsDir, "web-researcher", "toolbed.yaml")},
		{"~/dotfiles/toolbed.yaml", filepath.Join(userHome, "dotfiles", "toolbed.yaml")},
		{"../team/toolbed.yaml", filepath.Join(fileDir, "../team/toolbed.yaml")},
		{Include(abs), abs},
	}
	for _, tt := range tests {
		got, err := tt.in.Resolve(fileDir, userHome, setsDir)
		if err != nil || got != tt.want {
			t.Errorf("Resolve(%q) = %q, %v; want %q", tt.in, got, err, tt.want)
		}
	}
	for _, bad := range []Include{"", "set:", "set:Bad", "set:-bad", "set:a_b"} {
		if _, err := bad.Resolve(fileDir, userHome, setsDir); !errors.Is(err, ErrInvalid) {
			t.Errorf("Resolve(%q) error = %v, want ErrInvalid", bad, err)
		}
	}
}

// writeTemp writes text to a new file in a temporary folder.
func writeTemp(t *testing.T, name, text string) string { //nolint:funcorder // helper after the tests
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func readFile(t *testing.T, p string) string { //nolint:funcorder // helper after the tests
	t.Helper()
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestDecodeLoginCheck(t *testing.T) {
	t.Parallel()
	c, err := LoadConfig(writeTemp(t, "toolbed.yaml", `version: 1
tools:
  slack-cli:
    login: [slack-cli, auth, import]
    check: [slack-cli, auth, status]
  sling:
    login:
      - sling
      - login
    check:
      - sling
      - conns
      - list
`))
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Tools["slack-cli"].Login; !reflect.DeepEqual(got, []string{"slack-cli", "auth", "import"}) {
		t.Fatalf("slack-cli login = %q", got)
	}
	if got := c.Tools["slack-cli"].Check; !reflect.DeepEqual(got, []string{"slack-cli", "auth", "status"}) {
		t.Fatalf("slack-cli check = %q", got)
	}
	if got := c.Tools["sling"].Login; !reflect.DeepEqual(got, []string{"sling", "login"}) {
		t.Fatalf("sling login = %q", got)
	}
	if got := c.Tools["sling"].Check; !reflect.DeepEqual(got, []string{"sling", "conns", "list"}) {
		t.Fatalf("sling check = %q", got)
	}
	tests := []struct {
		name, text, line string
	}{
		{"login scalar", "version: 1\ntools:\n  x:\n    login: x login\n", "line 4"},
		{"check scalar", "version: 1\ntools:\n  x:\n    check: x status\n", "line 4"},
		{"login empty", "version: 1\ntools:\n  x:\n    login: []\n", "line 4"},
		{"check empty", "version: 1\ntools:\n  x:\n    check: []\n", "line 4"},
		{"login number", "version: 1\ntools:\n  x:\n    login: [x, 1]\n", "line 4"},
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
}
