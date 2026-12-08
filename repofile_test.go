package toolbed

import (
	"os"
	"path/filepath"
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
		{"file at the root", []string{"repo/.git/HEAD.x", "repo/.agent-toolbed.yaml"}, "repo", "repo/.agent-toolbed.yaml", true},
		{"call from a sub-folder", []string{"repo/.git/HEAD.x", "repo/.agent-toolbed.yaml", "repo/a/b"}, "repo/a/b", "repo/.agent-toolbed.yaml", true},
		{"worktree with a .git file", []string{".wt/task/repo/.git", ".wt/task/repo/.agent-toolbed.yaml", ".wt/task/repo/src"}, ".wt/task/repo/src", ".wt/task/repo/.agent-toolbed.yaml", true},
		{"no repository", []string{"plain/a"}, "plain/a", "", false},
		{"file above the repository root", []string{".agent-toolbed.yaml", "repo/.git/HEAD.x"}, "repo", "repo/.agent-toolbed.yaml", false},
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
