package toolbed

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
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
