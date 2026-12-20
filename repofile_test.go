package toolbed

import (
	"cmp"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestRepoFileFind(t *testing.T) {
	t.Parallel()
	mk := func(t *testing.T, root string, paths ...string) {
		t.Helper()
		for _, p := range paths {
			full := filepath.Join(root, p)
			if filepath.Ext(p) == "" && filepath.Base(p) != ".git" {
				if err := os.MkdirAll(full, 0o700); err != nil {
					t.Fatal(err)
				}
				continue
			}
			if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(full, []byte("needs: [jq]\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	tests := []struct {
		name  string
		paths []string
		from  string
		want  string
		ok    bool
	}{
		{"file at the root", []string{"repo/.git/HEAD.x", "repo/.toolbed.yaml"}, "repo", "repo/.toolbed.yaml", true},
		{"call from a sub-folder", []string{"repo/.git/HEAD.x", "repo/.toolbed.yaml", "repo/a/b"}, "repo/a/b", "repo/.toolbed.yaml", true},
		{"worktree with a .git file", []string{".wt/task/repo/.git", ".wt/task/repo/.toolbed.yaml", ".wt/task/repo/src"}, ".wt/task/repo/src", ".wt/task/repo/.toolbed.yaml", true},
		{"no repository", []string{"plain/a"}, "plain/a", "", false},
		{"file above the repository root", []string{".toolbed.yaml", "repo/.git/HEAD.x"}, "repo", "repo/.toolbed.yaml", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			home := filepath.Join(root, "home")
			base := filepath.Join(home, "src")
			mk(t, base, tt.paths...)
			got, ok, err := FindRepoFile(filepath.Join(base, tt.from), home)
			if err != nil {
				t.Fatal(err)
			}
			want := ""
			if tt.want != "" {
				want = filepath.Join(base, tt.want)
			}
			if got != want || ok != tt.ok {
				t.Fatalf("FindRepoFile = %q %v, want %q %v", got, ok, want, tt.ok)
			}
		})
	}
}

func TestRepoFileStopsAtUserHome(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	if err := os.Mkdir(filepath.Join(home, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(home, "notes")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	if p, _, err := FindRepoFile(sub, home); err != nil || p != "" {
		t.Fatalf("a home in git is a repository: %q, %v", p, err)
	}
}

func TestRepoFileEditKeepsFlowStyle(t *testing.T) {
	t.Parallel()
	p := writeTemp(t, RepoFileName, "# the team shares it\nneeds: [a, b]\n")
	r, err := LoadRepoFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Add("c"); err != nil {
		t.Fatal(err)
	}
	if changed, _ := r.Add("c"); changed {
		t.Fatal("a second Add changed the file")
	}
	if err := r.Save(); err != nil {
		t.Fatal(err)
	}
	if got, want := readFile(t, p), "# the team shares it\nneeds: [a, b, c]\n"; got != want {
		t.Fatalf("file = %q, want %q", got, want)
	}
	if _, err := r.Remove("a"); err != nil {
		t.Fatal(err)
	}
	if got, _ := r.Bytes(); string(got) != "# the team shares it\nneeds: [b, c]\n" {
		t.Fatalf("after remove: %q", got)
	}
}

func TestRepoFileRejects(t *testing.T) {
	t.Parallel()
	for _, text := range []string{"tools: [a]\n", "needs: [a/b]\n", "needs: a\n"} {
		if _, err := LoadRepoFile(writeTemp(t, RepoFileName, text)); err == nil {
			t.Errorf("%q: no error", text)
		}
	}
}

func TestRepoFileSkills(t *testing.T) {
	t.Parallel()
	p := writeTemp(t, RepoFileName, `needs: [jq]
tools:
  humanizer:
    skills:
      from: github:owner/repo/skills/humanizer
  notes:
    skills: {from: "local:./skills/notes", harnesses: [grok]}
`)
	r, err := LoadRepoFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Tools) != 2 {
		t.Fatalf("Tools = %+v", r.Tools)
	}
	if got := r.Tools["humanizer"].Skills.From; got != "github:owner/repo/skills/humanizer" {
		t.Fatalf("humanizer from = %q", got)
	}
	if got := r.Tools["notes"].Skills; got == nil || got.From != "local:./skills/notes" || len(got.Harnesses) != 1 || got.Harnesses[0] != "grok" {
		t.Fatalf("notes skills = %+v", got)
	}
	p = writeTemp(t, RepoFileName, "needs: []\ntools:\n  x:\n    from: github:owner/repo\n")
	if r, err = LoadRepoFile(p); err != nil || r.Tools["x"].From != "github:owner/repo" {
		t.Fatalf("from in a repository entry: %v, %v", r, err)
	}
	if _, err := LoadRepoFile(writeTemp(t, RepoFileName, "needs: []\ntools:\n  x:\n    state: ~/.x\n")); err == nil || !strings.Contains(err.Error(), "line 4") {
		t.Fatalf("state in a repository entry: %v", err)
	}
	for _, text := range []string{
		"needs: []\ntools:\n  x:\n    skills:\n      from: local:../x\n",
		"needs: []\ntools:\n  x:\n    skills:\n      from: local:~/x\n",
		"needs: []\ntools:\n  x:\n    skills:\n      from: local:/x\n",
		"needs: []\ntools:\n  x:\n    from: brew:jq\n",
	} {
		if _, err := LoadRepoFile(writeTemp(t, RepoFileName, text)); err == nil {
			t.Errorf("%q: no error", text)
		}
	}
}

func TestRepoFileSetSkill(t *testing.T) {
	t.Parallel()
	p := writeTemp(t, RepoFileName, `# team file
needs: [jq]
# the tool list
tools:
  # humanizer stays
  humanizer:
    skills: own
`)
	r, err := LoadRepoFile(p)
	if err != nil {
		t.Fatal(err)
	}
	changed, err := r.SetSkill("notes", SkillSpec{From: "local:./skills/notes"})
	if err != nil || !changed {
		t.Fatalf("SetSkill = %v, %v", changed, err)
	}
	if err := r.Save(); err != nil {
		t.Fatal(err)
	}
	text := readFile(t, p)
	for _, want := range []string{"# team file", "# the tool list", "# humanizer stays", "local:./skills/notes"} {
		if !strings.Contains(text, want) {
			t.Fatalf("file lost %q:\n%s", want, text)
		}
	}
	r, err = LoadRepoFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if r.Tools["notes"].Skills == nil || r.Tools["notes"].Skills.From != "local:./skills/notes" {
		t.Fatalf("notes = %+v", r.Tools["notes"])
	}
	if changed, err := r.SetSkill("notes", SkillSpec{From: "local:./skills/notes"}); err != nil || changed {
		t.Fatalf("a second SetSkill = %v, %v", changed, err)
	}
	if changed, err := r.RemoveSkill("humanizer"); err != nil || !changed {
		t.Fatalf("RemoveSkill = %v, %v", changed, err)
	}
	if changed, err := r.RemoveSkill("humanizer"); err != nil || changed {
		t.Fatalf("a second RemoveSkill = %v, %v", changed, err)
	}
	if err := r.Save(); err != nil {
		t.Fatal(err)
	}
	r, err = LoadRepoFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if r.Tools["humanizer"].Skills != nil {
		t.Fatalf("RemoveSkill left the skills part: %+v", r.Tools["humanizer"])
	}
}

func TestRepoFileSetSource(t *testing.T) {
	t.Parallel()
	const withSource = "needs: [jq]\ntools:\n  jq:\n    from: github:jqlang/jq@1.7.1\n"
	tests := []struct {
		name    string
		text    string // the file at the start; empty makes no file
		tool    string
		from    Source
		changed bool
		wantErr string // after "invalid: "; the path is <file>; empty is no error
		want    string // the file after the change; empty is no change
	}{
		{"a missing file gets the need and the source", "", "jq", "github:jqlang/jq@1.7.1", true, "", withSource},
		{"a new tool adds the need and the source", "needs: [jq]\n", "gh", "github:cli/cli@2.0.0", true, "",
			"needs: [jq, gh]\ntools:\n  gh:\n    from: github:cli/cli@2.0.0\n"},
		{"a missing need is added", "needs: [jq]\ntools:\n  gh:\n    from: github:cli/cli\n", "gh", "github:cli/cli", true, "",
			"needs: [jq, gh]\ntools:\n  gh:\n    from: github:cli/cli\n"},
		{"a new source replaces the old one", withSource, "jq", "github:jqlang/jq@1.8.0", true, "",
			"needs: [jq]\ntools:\n  jq:\n    from: github:jqlang/jq@1.8.0\n"},
		{"the same need and source changes nothing", withSource, "jq", "github:jqlang/jq@1.7.1", false, "", ""},
		{"a tool with a skill spec keeps its skill spec", "needs: [notes]\ntools:\n  notes:\n    skills:\n      from: local:./skills/notes\n",
			"notes", "github:owner/notes", true, "",
			"needs: [notes]\ntools:\n  notes:\n    skills:\n      from: local:./skills/notes\n    from: github:owner/notes\n"},
		{"an empty entry gets the source", "needs: [jq]\ntools:\n  jq:\n", "jq", "github:jqlang/jq", true, "",
			"needs: [jq]\ntools:\n  jq:\n    from: github:jqlang/jq\n"},
		// The encoder quotes a source in a flow mapping.
		{"a flow mapping stays a flow mapping", "needs: [jq]\ntools: {jq: {from: github:jqlang/jq}}\n", "gh", "github:cli/cli", true, "",
			"needs: [jq, gh]\ntools: {jq: {from: 'github:jqlang/jq'}, gh: {from: 'github:cli/cli'}}\n"},
		{"the comments stay", "# team file\nneeds: [jq]\n# the tool list\ntools:\n  # humanizer stays\n  humanizer:\n    skills: own\n",
			"notes", "github:owner/notes", true, "",
			"# team file\nneeds: [jq, notes]\n# the tool list\ntools:\n  # humanizer stays\n  humanizer:\n    skills: own\n  notes:\n    from: github:owner/notes\n"},
		{"an empty source is an error", "needs: [jq]\n", "gh", "", false, "<file>: from is empty", ""},
		{"a bad source is an error", "needs: [jq]\n", "jq", "brew:jq", false, `<file>: source "brew:jq": unknown backend "brew"`, ""},
		{"a bad name is an error", "needs: [jq]\n", "bad/name", "system", false, `tool name "bad/name": use letters, digits and . _ @ + -, or @scope/name`, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			p := filepath.Join(t.TempDir(), RepoFileName)
			if tt.text != "" {
				p = writeTemp(t, RepoFileName, tt.text)
			}
			r, err := LoadRepoFile(p)
			if err != nil {
				t.Fatal(err)
			}
			before := maps.Clone(r.Tools)
			changed, err := r.SetSource(tt.tool, tt.from)
			got, _ := r.Bytes() // Bytes never fails
			if tt.wantErr != "" {
				msg := strings.ReplaceAll(fmt.Sprint(err), p, "<file>")
				if changed || msg != ErrInvalid.Error()+": "+tt.wantErr || string(got) != tt.text {
					t.Fatalf("SetSource = %v, %q, file %q; want %q", changed, msg, got, tt.wantErr)
				}
				return
			}
			if err != nil || changed != tt.changed {
				t.Fatalf("SetSource = %v, %v; want changed %v", changed, err, tt.changed)
			}
			if want := cmp.Or(tt.want, tt.text); string(got) != want {
				t.Fatalf("file = %q, want %q", got, want)
			}
			if err := r.Save(); err != nil {
				t.Fatal(err)
			}
			if r, err = LoadRepoFile(p); err != nil {
				t.Fatal(err)
			}
			if !slices.Contains(r.Needs, tt.tool) || r.Tools[tt.tool].From != tt.from {
				t.Fatalf("after a save: needs %q, tool %+v", r.Needs, r.Tools[tt.tool])
			}
			for name, spec := range before {
				if name == tt.tool {
					spec.From = tt.from // only the source of this tool changes
				}
				if after := r.Tools[name]; !reflect.DeepEqual(after, spec) {
					t.Fatalf("after a save: %s = %+v, want %+v", name, after, spec)
				}
			}
		})
	}
}
