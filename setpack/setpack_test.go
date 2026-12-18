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

func spTestReadTar(t *testing.T, data []byte) []spTestEntry {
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
