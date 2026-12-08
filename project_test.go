package toolbed

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolve(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	tmp := t.TempDir()
	mk := func(p string) string {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(home, p), 0o700); err != nil {
			t.Fatal(err)
		}
		return filepath.Join(home, p)
	}
	write := func(p, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(home, p), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	mk("repo/.git")
	mk("repo/src/pkg")
	write("repo/.git/config", "[core]\n\tbare = false\n[remote \"origin\"]\n\turl = git@github.com:Org/repo.git\n")
	mk("main/.git/worktrees/t")
	mk("wt/t")
	write("wt/t/.git", "gitdir: "+filepath.Join(home, "main/.git/worktrees/t")+"\n")
	mk("w/repo/.git")
	mk("w/ws/docs")
	mk("w/.wt/task")
	tests := []struct {
		dir  string
		want Project
	}{
		{filepath.Join(home, "repo/src/pkg"), Project{Root: filepath.Join(home, "repo"), Kind: ProjectRepo, Name: "repo", Remote: "github.com/Org/repo"}},
		{filepath.Join(home, "wt/t"), Project{Root: filepath.Join(home, "main"), Kind: ProjectRepo, Name: "main"}},
		{filepath.Join(home, "w/.wt/task/repo/sub"), Project{Root: filepath.Join(home, "w/repo"), Kind: ProjectRepo, Name: "repo"}},
		{filepath.Join(home, "w/.wt/task"), Project{Root: filepath.Join(home, "w"), Kind: ProjectFolder, Name: "w"}},
		{filepath.Join(home, "w/ws/docs"), Project{Root: filepath.Join(home, "w/ws/docs"), Kind: ProjectFolder, Name: "docs"}},
		{"~/repo", Project{Root: filepath.Join(home, "repo"), Kind: ProjectRepo, Name: "repo", Remote: "github.com/Org/repo"}},
		{home, Project{Kind: ProjectNone}},
		{filepath.Join(tmp, "x"), Project{Kind: ProjectNone}},
		{"", Project{Kind: ProjectNone}},
		{"rel/dir", Project{Kind: ProjectNone}},
	}
	r := NewProjectResolver(home, []string{tmp})
	for _, tt := range tests {
		if got := r.Resolve(tt.dir); got != tt.want {
			t.Errorf("Resolve(%q) = %+v, want %+v", tt.dir, got, tt.want)
		}
	}
}

func TestResolveCache(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, "repo/.git"), 0o700); err != nil {
		t.Fatal(err)
	}
	r := NewProjectResolver(home, nil)
	n := 0
	r.stat = func(p string) (os.FileInfo, error) { n++; return os.Lstat(p) }
	dir := filepath.Join(home, "repo")
	r.Resolve(dir)
	first := n
	if r.Resolve(dir).Kind != ProjectRepo || n != first || first == 0 {
		t.Fatalf("stats: first %d, then %d", first, n)
	}
}

func TestRemoteName(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"git@github.com:Org/repo.git":            "github.com/Org/repo",
		"https://github.com/Org/repo.git":        "github.com/Org/repo",
		"https://user:pw@github.com/Org/repo":    "github.com/Org/repo",
		"ssh://git@gitlab.example.com/a/b/c.git": "gitlab.example.com/a/b/c",
	} {
		if got := remoteName(in); got != want {
			t.Errorf("remoteName(%q) = %q, want %q", in, got, want)
		}
	}
}
