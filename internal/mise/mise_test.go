package mise

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/trebi-ai/agent-toolbed/internal/fakebin"
)

// redirect sends each request to one test server, so no test reaches
// GitHub.
type redirect struct {
	to *url.URL
}

func TestMain(m *testing.M) { fakebin.Main(m) }

func TestEnsureDownloadsAndChecks(t *testing.T) {
	t.Parallel()
	body := []byte("#!/bin/sh\necho fake mise\n")
	srv, calls := server(t, body)
	client := &http.Client{Transport: redirect{to: mustURL(t, srv.URL)}}
	cache := t.TempDir()
	m, err := ensure(t.Context(), cache, pin{Asset: "mise-test", SHA256: sum(body)}, client)
	if err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(m.Path())
	// Windows has no exec bit.
	badMode := runtime.GOOS != "windows" && st != nil && st.Mode().Perm() != 0o755
	if err != nil || badMode || m.Path() != filepath.Join(cache, "mise", Version, "mise") {
		t.Fatalf("path %s, stat %v, %v", m.Path(), st, err)
	}
	if calls.Load() != 1 {
		t.Fatalf("calls = %d", calls.Load())
	}

	bad := t.TempDir()
	_, err = ensure(t.Context(), bad, pin{Asset: "mise-test", SHA256: sum([]byte("other"))}, client)
	if !errors.Is(err, ErrChecksum) {
		t.Fatalf("err = %v, want ErrChecksum", err)
	}
	files, _ := filepath.Glob(filepath.Join(bad, "mise", Version, "*"))
	hidden, _ := filepath.Glob(filepath.Join(bad, "mise", Version, ".*"))
	if len(files)+len(hidden) != 0 {
		t.Fatalf("files after a bad download: %v %v", files, hidden)
	}
}

func TestEnsureUsesCache(t *testing.T) {
	t.Parallel()
	body := []byte("#!/bin/sh\n")
	srv, calls := server(t, body)
	client := &http.Client{Transport: redirect{to: mustURL(t, srv.URL)}}
	cache := t.TempDir()
	p := pin{Asset: "mise-test", SHA256: sum(body)}
	for range 2 {
		if _, err := ensure(t.Context(), cache, p, client); err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("calls = %d, want 1", calls.Load())
	}
}

func TestEnsureHTTPError(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(srv.Close)
	client := &http.Client{Transport: redirect{to: mustURL(t, srv.URL)}}
	_, err := ensure(t.Context(), t.TempDir(), pin{Asset: "x", SHA256: sum(nil)}, client)
	if err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("err = %v", err)
	}
	if _, err := Ensure(t.Context(), t.TempDir(), "plan9-amd64", client); !errors.Is(err, ErrPlatform) {
		t.Fatalf("err = %v, want ErrPlatform", err)
	}
}

func TestEnsureZip(t *testing.T) {
	t.Parallel()
	exe := []byte("MZ fake mise")
	body := zipOf(t, map[string][]byte{"mise/bin/mise.exe": exe, "mise/README.md": []byte("read me")})
	srv, calls := server(t, body)
	client := &http.Client{Transport: redirect{to: mustURL(t, srv.URL)}}
	cache := t.TempDir()
	p := pin{Asset: "mise-test.zip", SHA256: sum(body)}
	for range 2 {
		m, err := ensure(t.Context(), cache, p, client)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(m.Path()); err != nil || string(got) != string(exe) || filepath.Base(m.Path()) != "mise.exe" {
			t.Fatalf("program %s = %q, %v", m.Path(), got, err)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("calls = %d, want 1", calls.Load())
	}
	if !p.cached(cache) {
		t.Fatal("not cached after ensure")
	}
	if _, err := os.Stat(filepath.Join(cache, "mise", Version, p.Asset)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the zip stays: %v", err)
	}
	// A changed program is not the pinned one.
	if err := os.WriteFile(p.program(cache), []byte("other"), 0o600); err != nil {
		t.Fatal(err)
	}
	if p.cached(cache) {
		t.Fatal("a changed mise.exe is cached")
	}

	empty := zipOf(t, map[string][]byte{"README.md": []byte("no program")})
	srv2, _ := server(t, empty)
	client2 := &http.Client{Transport: redirect{to: mustURL(t, srv2.URL)}}
	if _, err := ensure(t.Context(), t.TempDir(), pin{Asset: "mise-test.zip", SHA256: sum(empty)}, client2); !errors.Is(err, ErrNoProgram) {
		t.Fatalf("err = %v, want ErrNoProgram", err)
	}
}

func TestPinsComplete(t *testing.T) {
	t.Parallel()
	hex64 := regexp.MustCompile(`^[0-9a-f]{64}$`)
	for _, p := range []string{"darwin-arm64", "darwin-amd64", "linux-amd64", "linux-arm64", "windows-amd64", "windows-arm64"} {
		pn, ok := pins[p]
		if !ok || !hex64.MatchString(pn.SHA256) || !strings.Contains(pn.Asset, Version) {
			t.Errorf("%s: pin %+v", p, pn)
		}
	}
}

func TestPlatformName(t *testing.T) {
	t.Parallel()
	tests := map[string]string{
		"darwin-arm64": "macos-arm64", "darwin-amd64": "macos-x64", "linux-amd64": "linux-x64",
		"linux-arm64": "linux-arm64", "windows-amd64": "windows-x64", "windows-arm64": "windows-arm64",
	}
	for in, want := range tests {
		got, err := PlatformName(in)
		if err != nil || got != want {
			t.Errorf("PlatformName(%s) = %q, %v; want %q", in, got, err, want)
		}
		if back, err := FromPlatformName(want); err != nil || back != in {
			t.Errorf("FromPlatformName(%s) = %q, %v", want, back, err)
		}
	}
	for _, bad := range []string{"plan9-amd64", "linux-386", "linux"} {
		if _, err := PlatformName(bad); !errors.Is(err, ErrPlatform) {
			t.Errorf("PlatformName(%s): err = %v", bad, err)
		}
	}
}

func TestLockFileRoundTrip(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(filepath.Join("testdata", "mise.lock"))
	if err != nil {
		t.Fatal(err)
	}
	lf, err := parseLockFile(data)
	if err != nil {
		t.Fatal(err)
	}
	tools := lf.tools()
	if len(tools) != 2 || tools[0].Backend != "aqua:jqlang/jq" || tools[0].Version != "1.7.1" || len(tools[0].Assets) != 3 ||
		tools[1].Backend != "github:pimalaya/himalaya" || len(tools[1].Assets) != 2 {
		t.Fatalf("tools = %+v", tools)
	}
	if a := tools[0].Assets["windows-arm64"]; !strings.HasSuffix(a.URL, "jq-windows-amd64.exe") || !strings.HasPrefix(a.Checksum, "sha256:") {
		t.Fatalf("windows-arm64 asset = %+v", a)
	}
	lf.set(tools)
	out, err := lf.bytes()
	if err != nil {
		t.Fatal(err)
	}
	again, err := parseLockFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(again.doc, mustParse(t, data).doc) {
		t.Fatalf("round trip changed the tables:\n%s", out)
	}
	if !strings.Contains(string(out), "url_api") {
		t.Fatal("an unknown key is gone")
	}
}

func TestLockFileSpecifier(t *testing.T) {
	t.Parallel()
	lf, err := parseLockFile([]byte("[[tools.'aqua:jqlang/jq']]\nversion = '1.8.2'\nspecifiers = ['latest']\n"))
	if err != nil {
		t.Fatal(err)
	}
	lf.set([]Tool{{Backend: "aqua:jqlang/jq", Version: "1.8.2"}, {Backend: "aqua:mikefarah/yq", Version: "4.44.3"}})
	tools := lf.doc["tools"].(map[string]any)
	for backend, want := range map[string][]any{"aqua:jqlang/jq": {"latest", "1.8.2"}, "aqua:mikefarah/yq": {"4.44.3"}} {
		e := entries(tools[backend])
		if len(e) != 1 || !reflect.DeepEqual(e[0]["specifiers"], want) {
			t.Errorf("%s: entries = %+v", backend, e)
		}
	}
}

func TestMiseCalls(t *testing.T) {
	t.Parallel()
	bin := fakebin.New(t)
	fixture, err := os.ReadFile(filepath.Join("testdata", "mise.lock"))
	if err != nil {
		t.Fatal(err)
	}
	bin.File("mise.lock", string(fixture))
	bin.Program("mise", `echo "$*" >>"$FAKE_DIR/.out/argv"
/usr/bin/env >"$FAKE_DIR/.out/env"
case "$1" in
lock) /bin/cat "$FAKE_DIR/.out/mise.lock" >mise.lock;;
where) echo /data/mise/installs/aqua-jqlang-jq/1.7.1;;
registry) echo "github:pimalaya/himalaya aqua:pimalaya/himalaya cargo:himalaya asdf:x/himalaya";;
esac`)
	cache := t.TempDir()
	m := New(filepath.Join(bin.Path(), "mise"), cache).WithEnv([]string{"PATH=" + bin.Path(), "HOME=/h"}, nil)
	jq := Tool{Name: "jq", Backend: "aqua:jqlang/jq", Version: "1.7.1"}
	cargo := Tool{Name: "rbw", Backend: "cargo:rbw", Version: "1.13.2"}

	locked, err := m.Lock(t.Context(), []Tool{jq}, []string{"linux-x64", "macos-arm64"})
	if err != nil {
		t.Fatal(err)
	}
	if len(locked) != 1 || locked[0].Name != "jq" || len(locked[0].Assets) != 3 {
		t.Fatalf("Lock = %+v", locked)
	}
	cfg := readFile(t, filepath.Join(m.Root(), "mise.toml"))
	if !strings.Contains(cfg, "[tools]") || !strings.Contains(cfg, "'aqua:jqlang/jq' = '1.7.1'") {
		t.Fatalf("mise.toml = %q", cfg)
	}
	if err := m.Install(t.Context(), []Tool{locked[0], cargo}); err != nil {
		t.Fatal(err)
	}
	dir, err := m.Where(t.Context(), jq)
	if err != nil || dir != "/data/mise/installs/aqua-jqlang-jq/1.7.1" {
		t.Fatalf("Where = %q, %v", dir, err)
	}
	reg, err := m.Registry(t.Context(), "himalaya")
	if err != nil || !slices.Equal(reg, []string{"github:pimalaya/himalaya", "aqua:pimalaya/himalaya", "cargo:himalaya"}) {
		t.Fatalf("Registry = %v, %v", reg, err)
	}
	want := "lock --platform linux-x64,macos-arm64\n" +
		"install --locked aqua:jqlang/jq@1.7.1\n" +
		"install cargo:rbw@1.13.2\n" +
		"where aqua:jqlang/jq@1.7.1\n" +
		"registry himalaya\n"
	if got := readFile(t, filepath.Join(bin.Path(), ".out", "argv")); got != want {
		t.Fatalf("argv =\n%s\nwant\n%s", got, want)
	}
	env := readFile(t, filepath.Join(bin.Path(), ".out", "env"))
	for _, w := range []string{"MISE_TRUSTED_CONFIG_PATHS=" + m.Root() + "\n", "MISE_GLOBAL_CONFIG_FILE=" + filepath.Join(m.Root(), "global.toml") + "\n", "MISE_YES=1\n"} {
		if !strings.Contains(env, w) {
			t.Errorf("env has no %q", w)
		}
	}
	if strings.Contains(env, "MISE_DATA_DIR") {
		t.Error("env sets MISE_DATA_DIR")
	}
	if st, err := os.Stat(filepath.Join(m.Root(), "global.toml")); err != nil || st.Size() != 0 {
		t.Fatalf("global.toml: %v %v", st, err)
	}
}

func TestMiseError(t *testing.T) {
	t.Parallel()
	bin := fakebin.New(t)
	bin.Program("mise", `echo "mise ERROR no such tool" >&2; echo second >&2; exit 1`)
	m := New(filepath.Join(bin.Path(), "mise"), t.TempDir())
	_, err := m.Lock(t.Context(), []Tool{{Backend: "aqua:x/y", Version: "1"}}, []string{"linux-x64"})
	if err == nil || !strings.Contains(err.Error(), "no such tool") || strings.Contains(err.Error(), "second") {
		t.Fatalf("err = %v", err)
	}
}

func (r redirect) RoundTrip(req *http.Request) (*http.Response, error) {
	c := req.Clone(req.Context())
	c.URL.Scheme, c.URL.Host = r.to.Scheme, r.to.Host
	return http.DefaultTransport.RoundTrip(c)
}

func server(t *testing.T, body []byte) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if !strings.HasPrefix(r.URL.Path, "/jdx/mise/releases/download/v"+Version+"/") {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(body) // the test checks the result
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

func sum(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func mustURL(t *testing.T, s string) *url.URL {
	t.Helper()
	u, err := url.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func mustParse(t *testing.T, data []byte) lockFile {
	t.Helper()
	lf, err := parseLockFile(data)
	if err != nil {
		t.Fatal(err)
	}
	return lf
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func zipOf(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for name, data := range files {
		f, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
