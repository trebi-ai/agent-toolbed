package statepack

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/trebi-ai/agent-toolbed/internal/fakebin"
)

var update = flag.Bool("update", false, "write the contract files again")

// fixedTime is the mtime of the fixture files and the time of a pack.
var fixedTime = time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)

// fakeProbe answers each probe with code and records the calls.
type fakeProbe struct {
	mu    sync.Mutex
	code  int
	calls []string
}

func TestMain(m *testing.M) { fakebin.Main(m) }

func (f *fakeProbe) Run(_ context.Context, name string, args ...string) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, name+" "+strings.Join(args, " "))
	return f.code, nil
}

// slingTree is a state folder with a skipped bin and a data folder.
var slingTree = map[string]string{
	"bin/sling": "123456", "bin/a": "1", "bin/b": "22",
	"data/x.db": "hello", "env.yaml": "secret: 1",
}

func TestPlanSizes(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	writeTree(t, filepath.Join(home, ".sling"), slingTree)
	plan, err := newTestPacker(t, home, nil, "linux").Plan(t.Context(), []Entry{{Tool: "sling", Path: "~/.sling", Skip: []string{"bin"}}})
	if err != nil {
		t.Fatal(err)
	}
	it := plan.Items[0]
	if !it.Exists || it.Files != 2 || it.Bytes != 14 || plan.Bytes != 14 || it.Path != "~/.sling" {
		t.Fatalf("item = %+v", it)
	}
	if want := []Skipped{{Rel: "bin", Bytes: 9}}; !slices.Equal(it.Skipped, want) {
		t.Fatalf("skipped = %+v, want %+v", it.Skipped, want)
	}
}

func TestPlanMissingPath(t *testing.T) {
	t.Parallel()
	plan, err := newTestPacker(t, t.TempDir(), nil, "linux").Plan(t.Context(), []Entry{{Tool: "sling", Path: "~/.sling"}})
	if err != nil {
		t.Fatal(err)
	}
	it := plan.Items[0]
	if it.Exists || len(it.Warnings) != 1 || it.Warnings[0].Code != WarnPathMissing {
		t.Fatalf("item = %+v", it)
	}
}

func TestPlanOutsideHome(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	for _, p := range []string{"/etc/x", "~/../x", "rel/x", "~"} {
		_, err := newTestPacker(t, home, nil, "linux").Plan(t.Context(), []Entry{{Tool: "x", Path: p}})
		if !errors.Is(err, ErrOutsideHome) || !strings.Contains(err.Error(), "x") {
			t.Errorf("%s: err = %v", p, err)
		}
	}
	if _, err := newTestPacker(t, home, nil, "linux").Plan(t.Context(), nil); !errors.Is(err, ErrNoState) {
		t.Errorf("empty: err = %v", err)
	}
}

func TestPlanLarge(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	p := filepath.Join(home, ".big", "data")
	writeTree(t, filepath.Join(home, ".big"), map[string]string{"data": ""})
	if err := os.Truncate(p, LargeBytes+LargeBytes/10); err != nil {
		t.Fatal(err)
	}
	plan, err := newTestPacker(t, home, nil, "linux").Plan(t.Context(), []Entry{{Tool: "big", Path: "~/.big"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Warnings) != 1 || plan.Warnings[0].Code != WarnLarge {
		t.Fatalf("warnings = %+v", plan.Warnings)
	}
}

func TestPlanLogins(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	writeTree(t, filepath.Join(home, ".config/gh"), map[string]string{"hosts.yml": "x"})
	entries := []Entry{{Tool: "gh", Path: "~/.config/gh"}, {Tool: "jq"}}
	probe := &fakeProbe{}
	plan, err := newTestPacker(t, home, probe, "darwin").Plan(t.Context(), entries)
	if err != nil {
		t.Fatal(err)
	}
	want := []Login{{Tool: "gh", Store: StoreKeychain, Found: true, Command: "gh auth login"}}
	if !slices.Equal(plan.Logins, want) || !slices.Equal(probe.calls, []string{"security find-generic-password -s gh:github.com"}) {
		t.Fatalf("logins = %+v, calls %q", plan.Logins, probe.calls)
	}
	probe = &fakeProbe{}
	plan, err = newTestPacker(t, home, probe, "linux").Plan(t.Context(), entries)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Logins) != 1 || plan.Logins[0].Found || len(probe.calls) != 0 {
		t.Fatalf("linux: logins = %+v, calls %q", plan.Logins, probe.calls)
	}
}

func TestLoginsTableParses(t *testing.T) {
	t.Parallel()
	h, err := NewLoginHints(nil, "darwin")
	if err != nil {
		t.Fatal(err)
	}
	if l, ok := h.For(t.Context(), "gh"); !ok || l.Store != StoreKeychain || l.Found {
		t.Fatalf("gh = %+v %v", l, ok)
	}
	if _, ok := h.For(t.Context(), "jq"); ok {
		t.Fatal("jq has a login row")
	}
}

func TestPackManifestFirst(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	writeTree(t, filepath.Join(home, ".sling"), slingTree)
	names := tarNames(t, pack(t, home, []Entry{{Tool: "sling", Path: "~/.sling", Skip: []string{"bin"}}}))
	if len(names) < 3 || names[0] != manifestName || names[1] != lockName {
		t.Fatalf("names = %q", names)
	}
	for _, n := range names[2:] {
		if !strings.HasPrefix(n, filesPrefix+"sling/") && n != filesPrefix+"sling/" {
			t.Errorf("entry %q", n)
		}
		if strings.Contains(n, "/bin") {
			t.Errorf("skipped entry %q is in the pack", n)
		}
	}
}

// moreReader gives more bytes than the header of the file says.
type moreReader struct{ io.Reader }

func (moreReader) Close() error { return nil }

func TestPackChangedFile(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	writeTree(t, filepath.Join(home, ".tool"), map[string]string{"grow": "abc", "z": "z"})
	p := newTestPacker(t, home, nil, "linux")
	p.open = func(name string) (io.ReadCloser, error) {
		if filepath.Base(name) == "grow" {
			return moreReader{strings.NewReader("abcdefgh")}, nil
		}
		return os.Open(name)
	}
	plan, err := p.Plan(t.Context(), []Entry{{Tool: "tool", Path: "~/.tool"}})
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if err := p.Pack(t.Context(), plan, PackMeta{Platform: "linux-amd64"}, &b); err != nil {
		t.Fatal(err)
	}
	names := tarNames(t, b.Bytes())
	if !slices.Contains(names, filesPrefix+"tool/z") {
		t.Fatalf("names = %q", names)
	}
}

func TestManifestContract(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	writeTree(t, filepath.Join(home, ".sling"), slingTree)
	writeTree(t, filepath.Join(home, "Library/Application Support/himalaya"), map[string]string{"config.toml": "x = 1\n"})
	p := newTestPacker(t, home, &fakeProbe{}, "darwin")
	plan, err := p.Plan(t.Context(), []Entry{
		{Tool: "sling", Path: "~/.sling", Skip: []string{"bin", "logs"}},
		{Tool: "himalaya", Path: "~/Library/Application Support/himalaya"},
		{Tool: "gh"},
	})
	if err != nil {
		t.Fatal(err)
	}
	m := p.Manifest(plan, PackMeta{Needs: []string{"gh", "himalaya", "jq", "sling"}, NeedsFile: "~/work/repo/.agent-toolbed.yaml",
		ToolbedVersion: "0.1.0", Platform: "darwin-arm64"})
	got, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	file := filepath.Join("..", "contract", "state-manifest.v1.json")
	if *update {
		if err := os.WriteFile(file, got, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("manifest =\n%s\nwant\n%s", got, want)
	}
}

// writeTree writes files below root with mode 0600 and fixedTime. A name
// that ends in / is a folder.
func writeTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, text := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if strings.HasSuffix(name, "/") {
			if err := os.MkdirAll(p, 0o700); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, fixedTime, fixedTime); err != nil {
			t.Fatal(err)
		}
	}
}

func newTestPacker(t *testing.T, home string, probe probeRunner, goos string) *Packer {
	t.Helper()
	h, err := NewLoginHints(probe, goos)
	if err != nil {
		t.Fatal(err)
	}
	p := NewPacker(home, h, nil)
	p.now = func() time.Time { return fixedTime }
	return p
}

// tarNames gives the names of the entries of a gzip tar.
func tarNames(t *testing.T, data []byte) []string {
	t.Helper()
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gz)
	var names []string
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return names
		}
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, h.Name)
	}
}

// pack packs the entries below home.
func pack(t *testing.T, home string, entries []Entry) []byte {
	t.Helper()
	p := newTestPacker(t, home, &fakeProbe{}, "darwin")
	plan, err := p.Plan(t.Context(), entries)
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	meta := PackMeta{Needs: []string{"sling"}, Lock: []byte("version: 1\ntools: {}\n"), ToolbedVersion: "0.1.0", Platform: "linux-amd64"}
	if err := p.Pack(t.Context(), plan, meta, &b); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}
