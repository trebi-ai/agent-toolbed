package toolbed

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestSkillStoreReplace(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	store := m.open(Options{}).SkillStore()
	write := func(dir, name, text string, mode os.FileMode) {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), mode); err != nil {
			t.Fatal(err)
		}
	}
	src := t.TempDir()
	write(src, "SKILL.md", "one", 0o600)
	write(src, "run.sh", "#!/bin/sh\n", 0o755)
	if err := store.Replace("s", src); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(store.Path("s"), "SKILL.md")); got != "one" {
		t.Fatalf("SKILL.md = %q", got)
	}
	if runtime.GOOS != "windows" {
		checkMode(t, filepath.Join(store.Path("s"), "SKILL.md"), 0o600)
		checkMode(t, filepath.Join(store.Path("s"), "run.sh"), 0o700)
	}
	src2 := t.TempDir()
	write(src2, "SKILL.md", "two", 0o600)
	if err := store.Replace("s", src2); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(store.Path("s"), "SKILL.md")); got != "two" {
		t.Fatalf("SKILL.md after replace = %q", got)
	}
	if _, err := os.Stat(filepath.Join(store.Path("s"), "run.sh")); !os.IsNotExist(err) {
		t.Fatalf("the old copy stays: %v", err)
	}
	bad := t.TempDir()
	write(bad, "SKILL.md", "bad", 0o600)
	if runtime.GOOS != "windows" {
		if err := os.Symlink(filepath.Join(t.TempDir(), "outside"), filepath.Join(bad, "link")); err != nil {
			t.Fatal(err)
		}
		if err := store.Replace("s", bad); err == nil {
			t.Fatal("a link out of the folder passed")
		}
		if got := readFile(t, filepath.Join(store.Path("s"), "SKILL.md")); got != "two" {
			t.Fatalf("a failed copy changed the old copy to %q", got)
		}
		if err := store.Replace("s", filepath.Join(t.TempDir(), "missing")); err == nil {
			t.Fatal("a missing source passed")
		}
		if got := readFile(t, filepath.Join(store.Path("s"), "SKILL.md")); got != "two" {
			t.Fatalf("a failed copy changed the old copy to %q", got)
		}
	}
	for _, name := range []string{"a/b", "..", "", "a..b"} {
		if err := store.Replace(name, src); !errors.Is(err, ErrInvalid) {
			t.Errorf("Replace(%q): err = %v, want ErrInvalid", name, err)
		}
	}
	names, err := store.Names()
	if err != nil || len(names) != 1 || names[0] != "s" {
		t.Fatalf("Names = %v, %v", names, err)
	}
	if !store.Has("s") {
		t.Fatal("Has(s) is false")
	}
	if h, err := store.Hash("s"); err != nil || !strings.HasPrefix(h, "sha256:") {
		t.Fatalf("Hash = %q, %v", h, err)
	}
}

func TestSkillStoreLinkOut(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need a privilege on Windows")
	}
	m := newFakeMachine(t)
	store := m.open(Options{}).SkillStore()
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "SKILL.md"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../outside", filepath.Join(src, "link")); err != nil {
		t.Fatal(err)
	}
	err := store.Replace("s", src)
	if err == nil || !strings.Contains(err.Error(), "outside") {
		t.Fatalf("err = %v, want a link-out error", err)
	}
	if store.Has("s") {
		t.Fatal("a failed copy left a store entry")
	}
}

func TestGitHubCommit(t *testing.T) {
	t.Parallel()
	var path, accept, auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, accept, auth = r.URL.Path, r.Header.Get("Accept"), r.Header.Get("Authorization")
		_, _ = w.Write([]byte(strings.Repeat("ab", 20) + "\n"))
	}))
	defer srv.Close()
	g := gitHub{api: srv.URL, http: srv.Client(), token: "secret"}
	commit, err := g.Commit(t.Context(), "o", "r", "")
	if err != nil {
		t.Fatal(err)
	}
	if commit != strings.Repeat("ab", 20) || path != "/repos/o/r/commits/HEAD" {
		t.Fatalf("commit = %q, path = %q", commit, path)
	}
	if accept != "application/vnd.github.sha" || auth != "Bearer secret" {
		t.Fatalf("accept = %q, auth = %q", accept, auth)
	}
	g2 := gitHub{api: srv.URL, http: srv.Client()}
	if _, err := g2.Commit(t.Context(), "o", "r", "main"); err != nil {
		t.Fatal(err)
	}
	if path != "/repos/o/r/commits/main" || auth != "" {
		t.Fatalf("path = %q, auth = %q", path, auth)
	}
}

func TestGitHubFetch(t *testing.T) {
	t.Parallel()
	okTar := makeTar(t, []tarFile{
		{name: "o-r-abc/skills/humanizer/SKILL.md", body: "# Humanizer\n"},
		{name: "o-r-abc/skills/humanizer/sub.txt", body: "sub"},
		{name: "o-r-abc/other.txt", body: "other"},
	})
	var path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		_, _ = w.Write(okTar)
	}))
	defer srv.Close()
	dst := filepath.Join(t.TempDir(), "out")
	g := gitHub{api: srv.URL, http: srv.Client(), token: "secret"}
	if err := g.Fetch(t.Context(), "o", "r", "abc", "skills/humanizer", dst); err != nil {
		t.Fatal(err)
	}
	if path != "/repos/o/r/tarball/abc" {
		t.Fatalf("path = %q", path)
	}
	if got := readFile(t, filepath.Join(dst, "SKILL.md")); got != "# Humanizer\n" {
		t.Fatalf("SKILL.md = %q", got)
	}
	if got := readFile(t, filepath.Join(dst, "sub.txt")); got != "sub" {
		t.Fatalf("sub.txt = %q", got)
	}
	if _, err := os.Stat(filepath.Join(dst, "other.txt")); !os.IsNotExist(err) {
		t.Fatal("Fetch wrote a file outside the path")
	}
	for name, data := range map[string][]byte{
		"dotdot": makeTar(t, []tarFile{{name: "o-r-abc/../x", body: "x"}}),
		"link out": makeTar(t, []tarFile{{name: "o-r-abc/skills/humanizer/SKILL.md", body: "x"},
			{name: "o-r-abc/skills/humanizer/link", link: "../../../etc/passwd", typ: tar.TypeSymlink}}),
		"absolute": makeTar(t, []tarFile{{name: "/etc/passwd", body: "x"}}),
	} {
		bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write(data)
		}))
		g2 := gitHub{api: bad.URL, http: bad.Client()}
		err := g2.Fetch(t.Context(), "o", "r", "abc", "skills/humanizer", filepath.Join(t.TempDir(), "out"))
		bad.Close()
		if err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

type tarFile struct {
	name string
	body string
	link string
	typ  byte
}

func makeTar(t *testing.T, files []tarFile) []byte {
	t.Helper()
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	tw := tar.NewWriter(gz)
	for _, f := range files {
		typ := f.typ
		if typ == 0 {
			typ = tar.TypeReg
		}
		hdr := &tar.Header{Name: f.name, Mode: 0o600, Typeflag: typ, Size: int64(len(f.body))}
		if typ == tar.TypeSymlink {
			hdr.Linkname = f.link
			hdr.Size = 0
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if typ == tar.TypeReg {
			if _, err := tw.Write([]byte(f.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func checkMode(t *testing.T, p string, want os.FileMode) {
	t.Helper()
	st, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if got := st.Mode().Perm(); got != want {
		t.Fatalf("%s mode = %o, want %o", p, got, want)
	}
}
