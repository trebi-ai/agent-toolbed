package statepack

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// entry is one entry of a test archive.
type entry struct {
	h    tar.Header
	data string
}

func TestOpenArchiveBadFormat(t *testing.T) {
	t.Parallel()
	noManifest := buildArchive(t, nil, entry{h: tar.Header{Typeflag: tar.TypeReg, Name: "x"}, data: "x"})
	m := slingManifest()
	m.Format = 2
	for name, data := range map[string][]byte{"no manifest": noManifest, "format 2": buildArchive(t, m), "not gzip": []byte("plain")} {
		if _, err := OpenArchive(bytes.NewReader(data)); !errors.Is(err, ErrFormat) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	bad := slingManifest()
	bad.Items[0].Dir = "../x"
	if _, err := OpenArchive(bytes.NewReader(buildArchive(t, bad))); !errors.Is(err, ErrUnsafePath) {
		t.Errorf("bad dir: err = %v", err)
	}
}

func TestUnpackRejectsUnsafe(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need extra rights")
	}
	reg := func(name string) entry {
		return entry{h: tar.Header{Typeflag: tar.TypeReg, Name: name}, data: "bad"}
	}
	tests := []struct {
		name    string
		entries []entry
		setup   func(home, outside string)
	}{
		{"dot dot", []entry{reg(filesPrefix + "sling/../../x")}, nil},
		{"absolute", []entry{reg("/etc/passwd")}, nil},
		{"outside files", []entry{reg(archiveRoot + "x")}, nil},
		{"other tool", []entry{reg(filesPrefix + "evil/x")}, nil},
		{"link up", []entry{{h: tar.Header{Typeflag: tar.TypeSymlink, Name: filesPrefix + "sling/l", Linkname: "../../x"}}}, nil},
		{"link absolute", []entry{{h: tar.Header{Typeflag: tar.TypeSymlink, Name: filesPrefix + "sling/l", Linkname: "/etc"}}}, nil},
		{"hard link", []entry{{h: tar.Header{Typeflag: tar.TypeLink, Name: filesPrefix + "sling/l", Linkname: "/etc/passwd"}}}, nil},
		{"through a link here", []entry{reg(filesPrefix + "sling/out/x")}, func(home, outside string) {
			if err := os.MkdirAll(filepath.Join(home, ".sling"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, filepath.Join(home, ".sling", "out")); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			home, outside := t.TempDir(), t.TempDir()
			if tt.setup != nil {
				tt.setup(home, outside)
			}
			ok := reg(filesPrefix + "sling/first")
			res, err := unpackAll(t, home, buildArchive(t, slingManifest(), append([]entry{ok}, tt.entries...)...))
			if !errors.Is(err, ErrUnsafePath) {
				t.Fatalf("err = %v", err)
			}
			if res.Written != 1 {
				t.Errorf("written = %d; the entry before the bad one stays", res.Written)
			}
			if got := treeOf(t, outside); len(got) != 1 {
				t.Errorf("outside = %v", got)
			}
			if _, err := os.Lstat(filepath.Join(home, "x")); err == nil {
				t.Error("wrote ~/x")
			}
		})
	}
}

func TestPackRoundTrip(t *testing.T) {
	t.Parallel()
	a, b := t.TempDir(), t.TempDir()
	src := filepath.Join(a, ".sling")
	writeTree(t, src, slingTree)
	if err := os.Chmod(filepath.Join(src, "data/x.db"), 0o640); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Symlink("data/x.db", filepath.Join(src, "db")); err != nil {
			t.Fatal(err)
		}
	}
	data := pack(t, a, []Entry{{Tool: "sling", Path: "~/.sling", Skip: []string{"bin"}}})
	res, err := unpackAll(t, b, data)
	if err != nil {
		t.Fatal(err)
	}
	if res.Backed != 0 || res.Written == 0 {
		t.Fatalf("result = %+v", res)
	}
	want := treeOf(t, src)
	for k := range want {
		if k == "bin" || strings.HasPrefix(k, "bin/") || k == "." {
			delete(want, k)
		}
	}
	got := treeOf(t, filepath.Join(b, ".sling"))
	delete(got, ".")
	for k, v := range want {
		if strings.HasPrefix(v, "d") {
			v, got[k] = v[:10], got[k][:min(10, len(got[k]))]
		}
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
	if len(got) != len(want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestUnpackMerges(t *testing.T) {
	t.Parallel()
	a, b := t.TempDir(), t.TempDir()
	writeTree(t, filepath.Join(a, ".sling"), map[string]string{"env.yaml": "new"})
	writeTree(t, filepath.Join(b, ".sling"), map[string]string{"bin/old": "keep", "env.yaml": "old"})
	old := fixedTime.Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(b, ".sling/env.yaml"), old, old); err != nil {
		t.Fatal(err)
	}
	res, err := unpackAll(t, b, pack(t, a, []Entry{{Tool: "sling", Path: "~/.sling"}}))
	if err != nil {
		t.Fatal(err)
	}
	read := func(p string) string {
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	if read(filepath.Join(b, ".sling/bin/old")) != "keep" || read(filepath.Join(b, ".sling/env.yaml")) != "new" {
		t.Fatal("the merge lost a file")
	}
	backup := filepath.Join(b, ".agent-toolbed/backups", fixedTime.Format(backupStamp), "state/sling/env.yaml")
	if read(backup) != "old" || res.Backed != 1 {
		t.Fatalf("backup = %q, result %+v", read(backup), res)
	}
	if fi, err := os.Stat(backup); err != nil || fi.Mode().Perm() != 0o600 && runtime.GOOS != "windows" {
		t.Fatalf("backup mode = %v %v", fi, err)
	}
	if _, err := os.Stat(filepath.Join(b, ".sling/env.yaml"+tmpSuffix)); err == nil {
		t.Fatal("a temporary file stays")
	}
}

func TestUnpackKeepsNewer(t *testing.T) {
	t.Parallel()
	a, b := t.TempDir(), t.TempDir()
	writeTree(t, filepath.Join(a, ".sling"), map[string]string{"env.yaml": "archive"})
	writeTree(t, filepath.Join(b, ".sling"), map[string]string{"env.yaml": "newer here"})
	later := fixedTime.Add(time.Hour)
	target := filepath.Join(b, ".sling/env.yaml")
	if err := os.Chtimes(target, later, later); err != nil {
		t.Fatal(err)
	}
	data := pack(t, a, []Entry{{Tool: "sling", Path: "~/.sling"}})
	res, err := unpackAll(t, b, data)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(target); string(got) != "newer here" || res.Newer != 1 || res.Warnings[0].Code != WarnNewerHere {
		t.Fatalf("file %q, result %+v", got, res)
	}
	arc, err := OpenArchive(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	u := newTestUnpacker(b)
	plan, err := u.Plan(t.Context(), arc, nil)
	if err != nil {
		t.Fatal(err)
	}
	plan.OverwriteNewer = true
	if _, err := u.Unpack(t.Context(), arc, plan); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(target); string(got) != "archive" {
		t.Fatalf("file = %q; OverwriteNewer must overwrite", got)
	}
}

func TestUnpackOtherSystemWarns(t *testing.T) {
	t.Parallel()
	m := slingManifest()
	for platform, warns := range map[string]bool{"darwin-arm64": true, "linux-arm64": false} {
		m.Platform = platform
		a, err := OpenArchive(bytes.NewReader(buildArchive(t, m)))
		if err != nil {
			t.Fatal(err)
		}
		plan, err := newTestUnpacker(t.TempDir()).Plan(t.Context(), a, nil)
		if err != nil {
			t.Fatal(err)
		}
		got := slices.ContainsFunc(plan.Warnings, func(w Warning) bool { return w.Code == WarnNoPathHere })
		if got != warns {
			t.Errorf("%s: warnings %+v", platform, plan.Warnings)
		}
		if warns && plan.Warnings[0].Text != "packed on darwin: check that sling reads ~/.sling on linux" {
			t.Errorf("text = %q", plan.Warnings[0].Text)
		}
	}
}

func TestUnpackPlanErrors(t *testing.T) {
	t.Parallel()
	a, err := OpenArchive(bytes.NewReader(buildArchive(t, slingManifest())))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := newTestUnpacker(t.TempDir()).Plan(t.Context(), a, []string{"jq"}); !errors.Is(err, ErrNoState) {
		t.Errorf("unknown tool: err = %v", err)
	}
	for _, p := range []string{"/etc/x", "~/../x"} {
		m := slingManifest()
		m.Items[0].Path = p
		a, err := OpenArchive(bytes.NewReader(buildArchive(t, m)))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := newTestUnpacker(t.TempDir()).Plan(t.Context(), a, nil); !errors.Is(err, ErrOutsideHome) {
			t.Errorf("%s: err = %v", p, err)
		}
	}
}

func TestUnpackDryRunWritesNothing(t *testing.T) {
	t.Parallel()
	a, b := t.TempDir(), t.TempDir()
	writeTree(t, filepath.Join(a, ".sling"), map[string]string{"env.yaml": "new", "data/x": "x"})
	writeTree(t, filepath.Join(b, ".sling"), map[string]string{"env.yaml": "older"})
	old := fixedTime.Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(b, ".sling/env.yaml"), old, old); err != nil {
		t.Fatal(err)
	}
	before := treeOf(t, b)
	arc, err := OpenArchive(bytes.NewReader(pack(t, a, []Entry{{Tool: "sling", Path: "~/.sling"}})))
	if err != nil {
		t.Fatal(err)
	}
	u := newTestUnpacker(b)
	plan, err := u.Plan(t.Context(), arc, nil)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Targets[0].Overwrites != -1 {
		t.Fatalf("overwrites before the read = %d", plan.Targets[0].Overwrites)
	}
	res, err := u.Check(t.Context(), arc, plan)
	if err != nil {
		t.Fatal(err)
	}
	if res.Written != 2 || res.Backed != 1 || plan.Targets[0].Overwrites != 1 {
		t.Fatalf("result %+v, target %+v", res, plan.Targets[0])
	}
	after := treeOf(t, b)
	if len(before) != len(after) {
		t.Fatalf("tree changed: %v → %v", before, after)
	}
	for k, v := range before {
		if after[k] != v {
			t.Fatalf("%s changed: %q → %q", k, v, after[k])
		}
	}
}

func TestUnpackFromStream(t *testing.T) {
	t.Parallel()
	a, b := t.TempDir(), t.TempDir()
	writeTree(t, filepath.Join(a, ".sling"), slingTree)
	p := newTestPacker(t, a, nil, "linux")
	plan, err := p.Plan(t.Context(), []Entry{{Tool: "sling", Path: "~/.sling"}})
	if err != nil {
		t.Fatal(err)
	}
	pr, pw := io.Pipe()
	go func() { pw.CloseWithError(p.Pack(t.Context(), plan, PackMeta{Platform: "linux-amd64"}, pw)) }()
	arc, err := OpenArchive(pr)
	if err != nil {
		t.Fatal(err)
	}
	u := newTestUnpacker(b)
	up, err := u.Plan(t.Context(), arc, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := u.Unpack(t.Context(), arc, up)
	if err != nil {
		t.Fatal(err)
	}
	if res.Written != 5 {
		t.Fatalf("written = %d", res.Written)
	}
	if got, err := os.ReadFile(filepath.Join(b, ".sling/bin/sling")); err != nil || string(got) != "123456" {
		t.Fatalf("bin/sling = %q %v", got, err)
	}
}

// buildArchive writes a gzip tar with the manifest, an empty lock and the
// entries. A nil manifest leaves out both.
func buildArchive(t *testing.T, m *Manifest, entries ...entry) []byte {
	t.Helper()
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	tw := tar.NewWriter(gz)
	write := func(h tar.Header, data string) {
		if h.Typeflag == tar.TypeReg {
			h.Size = int64(len(data))
		}
		if h.Mode == 0 {
			h.Mode = 0o600
		}
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(data)); err != nil {
			t.Fatal(err)
		}
	}
	if m != nil {
		data, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		write(tar.Header{Typeflag: tar.TypeReg, Name: manifestName}, string(data))
		write(tar.Header{Typeflag: tar.TypeReg, Name: lockName}, "")
	}
	for _, e := range entries {
		write(e.h, e.data)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func slingManifest() *Manifest {
	return &Manifest{Format: Format, Platform: "linux-amd64",
		Items: []ManifestItem{{Tool: "sling", Dir: "sling", Path: "~/.sling", Files: 1, Bytes: 1}}}
}

func newTestUnpacker(home string) *Unpacker {
	u := NewUnpacker(home, filepath.Join(home, ".agent-toolbed", "backups"), nil)
	u.now = func() time.Time { return fixedTime }
	u.goos = "linux"
	return u
}

// unpackAll opens data and unpacks all its folders below home.
func unpackAll(t *testing.T, home string, data []byte) (*UnpackResult, error) {
	t.Helper()
	a, err := OpenArchive(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	u := newTestUnpacker(home)
	plan, err := u.Plan(t.Context(), a, nil)
	if err != nil {
		t.Fatal(err)
	}
	return u.Unpack(t.Context(), a, plan)
}

// treeOf gives each path below root with its kind, mode, mtime and text.
func treeOf(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		fi, err := d.Info()
		if err != nil {
			return err
		}
		v := fi.Mode().String()
		switch {
		case fi.Mode().IsRegular():
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			v += " " + fi.ModTime().UTC().Format(time.RFC3339) + " " + string(data)
		case fi.Mode()&fs.ModeSymlink != 0:
			target, _ := os.Readlink(p)
			v += " " + target
		}
		out[filepath.ToSlash(rel)] = v
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}
