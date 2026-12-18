package setpack

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/trebi-ai/agent-toolbed/internal/fakebin"
)

func TestMain(m *testing.M) { fakebin.Main(m) }

type spTestEntry struct {
	hdr  tar.Header
	data []byte
}

func TestWriterManifestFirst(t *testing.T) {
	t.Parallel()
	cfg := []byte("version: 1\ntools:\n")
	lock := []byte("version: 1\ntools:\n")
	var buf bytes.Buffer
	w := NewWriter(&buf)
	if err := w.AddFile(ConfigName, cfg, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := w.AddFile(LockName, lock, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(Manifest{Name: "demo"}); err != nil {
		t.Fatal(err)
	}
	entries := spTestReadTar(t, buf.Bytes())
	if len(entries) != 3 || entries[0].hdr.Name != ManifestName {
		t.Fatalf("entries = %+v", entries)
	}
	var m Manifest
	if err := json.Unmarshal(entries[0].data, &m); err != nil {
		t.Fatal(err)
	}
	if m.Format != Format || m.Name != "demo" || len(m.Files) != 2 {
		t.Fatalf("manifest = %+v", m)
	}
	for _, e := range entries[1:] {
		sum := sha256.Sum256(e.data)
		want := "sha256:" + hex.EncodeToString(sum[:])
		if m.Files[e.hdr.Name] != want {
			t.Fatalf("%s hash = %q, want %q", e.hdr.Name, m.Files[e.hdr.Name], want)
		}
	}
}

func TestAddDirModes(t *testing.T) {
	t.Parallel()
	src := spTestDir(t, map[string]string{"SKILL.md": "# S\n", "run.sh": "#!/bin/sh\n"},
		map[string]os.FileMode{"run.sh": 0o755})
	var buf bytes.Buffer
	w := NewWriter(&buf)
	cp, err := w.AddDir("report-style", src)
	if err != nil {
		t.Fatal(err)
	}
	if cp.Files != 2 || cp.Bytes != 14 {
		t.Fatalf("copy = %+v", cp)
	}
	if err := w.Close(Manifest{Name: "demo"}); err != nil {
		t.Fatal(err)
	}
	entries := spTestReadTar(t, buf.Bytes())
	for _, e := range entries {
		if runtime.GOOS == "windows" {
			continue
		}
		if e.hdr.Name == SkillsDir+"report-style/run.sh" && e.hdr.Mode != 0o755 {
			t.Fatalf("run.sh mode = %o, want 755", e.hdr.Mode)
		}
		if e.hdr.Name == SkillsDir+"report-style/SKILL.md" && e.hdr.Mode != 0o600 {
			t.Fatalf("SKILL.md mode = %o, want 600", e.hdr.Mode)
		}
	}
}

func TestAddDirSkips(t *testing.T) {
	t.Parallel()
	src := spTestDir(t, map[string]string{
		"SKILL.md":               "# S\n",
		".git/HEAD":              "x",
		"node_modules/pkg/a.txt": "a",
		".DS_Store":              "x",
	}, nil)
	var buf bytes.Buffer
	w := NewWriter(&buf)
	cp, err := w.AddDir("s", src)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Close(Manifest{Name: "demo"}); err != nil {
		t.Fatal(err)
	}
	for _, e := range spTestReadTar(t, buf.Bytes()) {
		if strings.Contains(e.hdr.Name, ".git") || strings.Contains(e.hdr.Name, "node_modules") || strings.Contains(e.hdr.Name, ".DS_Store") {
			t.Fatalf("skipped path in tar: %s", e.hdr.Name)
		}
	}
	joined := strings.Join(cp.Skipped, ",")
	for _, want := range []string{".git", "node_modules", ".DS_Store"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("Skipped = %q, want %s", cp.Skipped, want)
		}
	}
}

func TestCheckSecret(t *testing.T) {
	t.Parallel()
	bad := []string{
		".env", ".env.local", "key.pem", "key.key", "cert.p12", "cert.pfx",
		"id_rsa", "id_rsa.pub", "id_ed25519", "id_ecdsa", "db.kdbx",
		".netrc", ".npmrc", ".pypirc", "credentials.json", "credentials-prod.json",
		"my-token.txt", "ClientSecret.txt",
	}
	for _, name := range bad {
		if err := CheckSecret(name, []byte("x")); err == nil {
			t.Errorf("CheckSecret(%q) = nil, want an error", name)
		} else {
			var se *SecretFileError
			if !errors.As(err, &se) || se.Path != name || se.Why == "" {
				t.Errorf("CheckSecret(%q) = %#v", name, err)
			}
		}
	}
	if err := CheckSecret("notes.md", []byte("-----BEGIN RSA PRIVATE KEY-----\n")); err == nil {
		t.Error("a private key head passed")
	}
	for _, name := range []string{"SKILL.md", "notes.md", "toolbed.yaml"} {
		if err := CheckSecret(name, []byte("# notes\n")); err != nil {
			t.Errorf("CheckSecret(%q) = %v", name, err)
		}
	}
}

func TestAddDirLinkOutside(t *testing.T) {
	t.Parallel()
	src := spTestDir(t, map[string]string{"SKILL.md": "# S\n"}, nil)
	if err := os.Symlink("../../outside", filepath.Join(src, "bad")); err != nil {
		t.Skipf("symlink: %v", err)
	}
	var buf bytes.Buffer
	w := NewWriter(&buf)
	if _, err := w.AddDir("s", src); !errors.Is(err, ErrLinkOutside) {
		t.Fatalf("AddDir err = %v, want ErrLinkOutside", err)
	}
}

func spTestReadTar(t *testing.T, data []byte) []spTestEntry { //nolint:funcorder // test helper
	t.Helper()
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close() //nolint:errcheck // read only
	tr := tar.NewReader(gz)
	var out []spTestEntry
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, spTestEntry{hdr: *hdr, data: b})
	}
}

func TestOpenRoundTrip(t *testing.T) {
	t.Parallel()
	cfg := []byte("version: 1\ntools:\n")
	lock := []byte("version: 1\ntools:\n")
	src := spTestDir(t, map[string]string{"SKILL.md": "# S\n", "run.sh": "#!/bin/sh\n"},
		map[string]os.FileMode{"run.sh": 0o755})
	var buf bytes.Buffer
	w := NewWriter(&buf)
	if err := w.AddFile(ConfigName, cfg, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := w.AddFile(LockName, lock, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := w.AddDir("report-style", src); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(Manifest{Name: "demo"}); err != nil {
		t.Fatal(err)
	}
	a, err := Open(bytes.NewReader(buf.Bytes()), 0)
	if err != nil {
		t.Fatal(err)
	}
	if a.Manifest.Name != "demo" || !bytes.Equal(a.Config, cfg) || !bytes.Equal(a.Lock, lock) {
		t.Fatalf("archive = %+v", a)
	}
	if got := a.Skills(); !slices.Equal(got, []string{"report-style"}) {
		t.Fatalf("Skills = %q", got)
	}
	dir := filepath.Join(t.TempDir(), "sets", "demo")
	if err := a.Unpack(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir + ".partial"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("partial stays: %v", err)
	}
	if got := string(spTestReadFile(t, filepath.Join(dir, ConfigName))); got != string(cfg) {
		t.Fatalf("config = %q", got)
	}
	run := filepath.Join(dir, "skills", "report-style", "run.sh")
	if runtime.GOOS != "windows" {
		st, err := os.Stat(run)
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != 0o755 {
			t.Fatalf("run.sh mode = %o", st.Mode().Perm())
		}
	}
}

func TestOpenBadHash(t *testing.T) {
	t.Parallel()
	data := spTestTar(t, []spTestEntry{
		{hdr: tar.Header{Name: ManifestName}, data: spTestManifest(t, map[string]string{
			ConfigName: hashBytes([]byte("version: 1\ntools:\n")),
		})},
		{hdr: tar.Header{Name: ConfigName, Typeflag: tar.TypeReg, Mode: 0o644}, data: []byte("version: 1\ntools:\nX")},
	})
	_, err := Open(bytes.NewReader(data), 0)
	if !errors.Is(err, ErrHash) || !strings.Contains(err.Error(), ConfigName) {
		t.Fatalf("err = %v", err)
	}
}

func TestOpenUnsafe(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		entry spTestEntry
	}{
		{"absolute", spTestEntry{hdr: tar.Header{Name: "/etc/x", Typeflag: tar.TypeReg}, data: []byte("x")}},
		{"parent", spTestEntry{hdr: tar.Header{Name: "../x", Typeflag: tar.TypeReg}, data: []byte("x")}},
		{"link", spTestEntry{hdr: tar.Header{Name: SkillsDir + "s/link", Typeflag: tar.TypeSymlink, Linkname: "/"}, data: nil}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			files := map[string]string{ConfigName: hashBytes([]byte("version: 1\ntools:\n"))}
			switch tt.name {
			case "absolute":
				files["/etc/x"] = hashBytes([]byte("x"))
			case "parent":
				files["../x"] = hashBytes([]byte("x"))
			case "link":
				files[SkillsDir+"s/link"] = hashBytes([]byte("/"))
			}
			data := spTestTar(t, []spTestEntry{
				{hdr: tar.Header{Name: ManifestName}, data: spTestManifest(t, files)},
				{hdr: tar.Header{Name: ConfigName, Typeflag: tar.TypeReg}, data: []byte("version: 1\ntools:\n")},
				tt.entry,
			})
			if _, err := Open(bytes.NewReader(data), 0); !errors.Is(err, ErrUnsafePath) {
				t.Fatalf("err = %v, want ErrUnsafePath", err)
			}
		})
	}
}

func TestOpenYAMLSet(t *testing.T) {
	t.Parallel()
	text := "version: 1\ntools:\n  jq:\n    from: github:jqlang/jq\nlock:\n  version: 1\n  tools:\n    jq:\n      version: 1.7.1\n"
	a, err := Open(strings.NewReader(text), 0)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(a.Config), "lock:") || !strings.Contains(string(a.Config), "jq:") ||
		!strings.Contains(string(a.Lock), "1.7.1") || len(a.Skills()) != 0 {
		t.Fatalf("config = %s\nlock = %s", a.Config, a.Lock)
	}
	if _, err := Open(strings.NewReader("version: 1\ntools:\n"), 0); !errors.Is(err, ErrNotSet) {
		t.Fatalf("no lock key err = %v", err)
	}
}

func TestOpenTooLarge(t *testing.T) {
	t.Parallel()
	if _, err := Open(strings.NewReader("version: 1\nlock:\n  version: 1\n"), 8); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err = %v, want ErrTooLarge", err)
	}
}

func spTestManifest(t *testing.T, files map[string]string) []byte {
	t.Helper()
	data, err := json.Marshal(Manifest{Format: Format, Name: "demo", Files: files})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func spTestTar(t *testing.T, entries []spTestEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		hdr := e.hdr
		if hdr.Typeflag == 0 {
			hdr.Typeflag = tar.TypeReg
		}
		if hdr.Typeflag == tar.TypeReg {
			hdr.Size = int64(len(e.data))
		}
		if err := tw.WriteHeader(&hdr); err != nil {
			t.Fatal(err)
		}
		if len(e.data) > 0 {
			if _, err := tw.Write(e.data); err != nil {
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
	return buf.Bytes()
}

func spTestReadFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func spTestDir(t *testing.T, files map[string]string, modes map[string]os.FileMode) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		mode := os.FileMode(0o600)
		if modes != nil && modes[name] != 0 {
			mode = modes[name]
		}
		if err := os.WriteFile(p, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}
