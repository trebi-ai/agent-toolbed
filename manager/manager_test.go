package manager

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/trebi-ai/agent-toolbed/internal/fakebin"
)

// machine is a fake machine: a folder of fake programs, a home and the
// managers that detect finds.
type machine struct {
	t    *testing.T
	bin  *fakebin.Dir
	home string
	env  map[string]string
	goos string
}

const brewJSON = `{"formulae":[
 {"name":"himalaya","tap":"homebrew/core","urls":{"stable":{"url":"https://example.com/himalaya-1.2.0.tar.gz"}},"installed":[{"version":"1.2.0"}]},
 {"name":"imagemagick","tap":"homebrew/core","installed":[{"version":"7.1.1-41"}]}],"casks":[]}`

func TestManagerList(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		goos    string
		program string
		body    string
		out     string
		want    []Package
	}{
		{"brew json", "darwin", "brew", `case "$1" in --prefix) echo /opt/fake;; info) /bin/cat "$FAKE_DIR/.out/x";; esac`, brewJSON,
			[]Package{{Manager: "brew", Name: "himalaya", Version: "1.2.0"}, {Manager: "brew", Name: "imagemagick", Version: "7.1.1-41"}}},
		{"cargo regex with bins", "darwin", "cargo", `[ "$1" = install ] && /bin/cat "$FAKE_DIR/.out/x"; exit 0`,
			"tauri-cli v2.12.1:\n    cargo-tauri\nripgrep v14.1.0:\n    rg\nlocal v0.1.0 (/src/local):\n    local\n",
			[]Package{{Manager: "cargo", Name: "tauri-cli", Version: "2.12.1", Bins: []string{"cargo-tauri"}},
				{Manager: "cargo", Name: "ripgrep", Version: "14.1.0", Bins: []string{"rg"}},
				{Manager: "cargo", Name: "local", Version: "0.1.0", Bins: []string{"local"}}}},
		{"uv regex", "darwin", "uv", `case "$1 $2" in "tool dir") echo /tmp/uv-tools;; "tool list") /bin/cat "$FAKE_DIR/.out/x";; esac; exit 0`,
			"ruff v0.6.9\n- ruff\nllm v0.19\n- llm\n",
			[]Package{{Manager: "uv", Name: "ruff", Version: "0.6.9", Bins: []string{"ruff"}}, {Manager: "uv", Name: "llm", Version: "0.19", Bins: []string{"llm"}}}},
		{"npm json map", "darwin", "npm", `case "$1" in prefix) echo /opt/node;; ls) /bin/cat "$FAKE_DIR/.out/x";; esac`,
			`{"name":"lib","dependencies":{"@anthropic-ai/claude-code":{"version":"2.0.1"},"npm":{"version":"10.9.3"}}}`,
			[]Package{{Manager: "npm", Name: "@anthropic-ai/claude-code", Version: "2.0.1"}, {Manager: "npm", Name: "npm", Version: "10.9.3"}}},
		{"mise json with arrays", "darwin", "mise", `[ "$1" = ls ] && /bin/cat "$FAKE_DIR/.out/x"; exit 0`,
			`{"github:x/y":[{"version":"1.0.0","install_path":"/m/installs/x/1.0.0"}],"node":[{"version":"22.1.0","install_path":"/m/n/22"},{"version":"24.1.0","install_path":"/m/n/24"}]}`,
			[]Package{{Manager: "mise", Name: "github:x/y", Version: "1.0.0", Path: "/m/installs/x/1.0.0"},
				{Manager: "mise", Name: "node", Version: "22.1.0", Path: "/m/n/22"}, {Manager: "mise", Name: "node", Version: "24.1.0", Path: "/m/n/24"}}},
		{"dpkg-query regex", "linux", "dpkg-query", `/bin/cat "$FAKE_DIR/.out/x"`, "jq 1.6-2.1ubuntu3\nlibc-bin 2.35-0ubuntu3\n",
			[]Package{{Manager: "apt", Name: "jq", Version: "1.6-2.1ubuntu3"}, {Manager: "apt", Name: "libc-bin", Version: "2.35-0ubuntu3"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			m := newMachine(t)
			m.goos = tt.goos
			m.bin.File("x", tt.out)
			m.bin.Program(tt.program, tt.body)
			if tt.program == "dpkg-query" {
				m.bin.Program("dpkg", "exit 0")
			}
			ms := m.managers()
			if len(ms) != 1 {
				t.Fatalf("managers = %d, want 1", len(ms))
			}
			got, err := ms[0].List(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("List =\n%+v\nwant\n%+v", got, tt.want)
			}
		})
	}
}

func TestManagerListOnce(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.bin.File("x", brewJSON)
	m.bin.Program("brew", `case "$1" in --prefix) echo /opt/fake;; info) echo run >>"$FAKE_DIR/.out/count"; /bin/cat "$FAKE_DIR/.out/x";; esac`)
	b := m.managers()[0]
	for range 3 {
		if _, err := b.List(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(filepath.Join(m.bin.Path(), ".out", "count"))
	if err != nil || string(data) != "run\n" {
		t.Fatalf("list ran %q, want once", data)
	}
}

func TestOwnerOf(t *testing.T) {
	t.Parallel()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name  string
		setup func(m *machine) string
		want  Package
		ok    bool
	}{
		{"brew link chain", func(m *machine) string {
			prefix := filepath.Join(m.home, "brew")
			m.bin.File("x", brewJSON)
			m.bin.Program("brew", `case "$1" in --prefix) echo '`+prefix+`';; info) /bin/cat "$FAKE_DIR/.out/x";; esac`)
			m.file(filepath.Join(prefix, "Cellar/himalaya/1.2.0/bin/himalaya"))
			return m.link("../Cellar/himalaya/1.2.0/bin/himalaya", filepath.Join(prefix, "bin/himalaya"))
		}, Package{Manager: "brew", Name: "himalaya", Version: "1.2.0"}, true},
		{"nvm path", func(m *machine) string {
			m.bin.Program("test", `[ -d "$2" ]`)
			return m.file(filepath.Join(m.home, ".nvm/versions/node/v22.19.0/bin/node"))
		}, Package{Manager: "nvm", Name: "node", Version: "22.19.0"}, true},
		{"mise install path", func(m *machine) string {
			data := filepath.Join(m.home, "mise")
			m.env["MISE_DATA_DIR"] = data
			m.bin.File("x", fmtMise(data))
			m.bin.Program("mise", `[ "$1" = ls ] && /bin/cat "$FAKE_DIR/.out/x"; exit 0`)
			return m.file(filepath.Join(data, "installs/github-slingdata-io-sling-cli/1.6.8/bin/sling"))
		}, Package{Manager: "mise", Name: "github:slingdata-io/sling-cli", Version: "1.6.8"}, true},
		{"cargo bin by list", func(m *machine) string {
			m.bin.File("x", "tauri-cli v2.12.1:\n    cargo-tauri\n")
			m.bin.Program("cargo", `[ "$1" = install ] && /bin/cat "$FAKE_DIR/.out/x"; exit 0`)
			return m.file(filepath.Join(m.home, ".cargo/bin/cargo-tauri"))
		}, Package{Manager: "cargo", Name: "tauri-cli", Version: "2.12.1", Bins: []string{"cargo-tauri"}}, true},
		{"go binary through build info", func(m *machine) string {
			gobin := filepath.Join(m.home, "go/bin")
			m.bin.Program("go", `case "$2" in GOBIN) echo '`+gobin+`';; GOPATH) echo '`+filepath.Join(m.home, "go")+`';; esac`)
			return m.link(exe, filepath.Join(gobin, "tool"))
		}, Package{Manager: "go", Name: "tool"}, true},
		{"dpkg owner command", func(m *machine) string {
			m.goos = "linux"
			m.bin.File("x", "jq 1.6-2.1\n")
			m.bin.Program("dpkg", `case "$1" in -S) echo "jq: $2";; --version) exit 0;; *) exit 1;; esac`)
			m.bin.Program("dpkg-query", `/bin/cat "$FAKE_DIR/.out/x"`)
			return m.file(filepath.Join(m.home, "usr/bin/jq"))
		}, Package{Manager: "apt", Name: "jq", Version: "1.6-2.1"}, true},
		{"a copy with no owner", func(m *machine) string {
			return m.file(filepath.Join(m.home, "local/bin/x"))
		}, Package{}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			m := newMachine(t)
			path := tt.setup(m)
			got, ok, err := OwnerOf(context.Background(), m.managers(), path)
			if err != nil {
				t.Fatal(err)
			}
			got.Path, got.Source = "", ""
			if ok != tt.ok || !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("OwnerOf = %+v %v, want %+v %v", got, ok, tt.want, tt.ok)
			}
		})
	}
}

func TestGoBuildInfo(t *testing.T) {
	t.Parallel()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	pk, ok := goBuildInfo(exe)
	if !ok || pk.Name == "" || pk.Manager != "go" {
		t.Fatalf("goBuildInfo = %+v %v", pk, ok)
	}
	if _, ok := goBuildInfo(filepath.Join(t.TempDir(), "none")); ok {
		t.Fatal("a missing file has build info")
	}
}

func TestManagerBinsAndSource(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	prefix := filepath.Join(m.home, "brew")
	m.bin.Program("brew", `[ "$1" = --prefix ] && echo '`+prefix+`'`)
	m.file(filepath.Join(prefix, "Cellar/imagemagick/7.1.1-41/bin/magick"))
	m.file(filepath.Join(prefix, "Cellar/imagemagick/7.1.1-41/bin/convert"))
	b := m.managers()[0]
	bins, err := b.Bins(context.Background(), Package{Name: "imagemagick", Version: "7.1.1-41"})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(bins)
	if !slices.Equal(bins, []string{"convert", "magick"}) {
		t.Fatalf("Bins = %v", bins)
	}
	if s, ok := b.Source(Package{Name: "jq", Version: "1.7"}); ok {
		t.Fatalf("brew has no source template, got %q", s)
	}
}

func TestManagerArgv(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.bin.Program("brew", `[ "$1" = --prefix ] && echo /opt/fake`)
	m.bin.Program("npm", `[ "$1" = prefix ] && echo /opt/node; exit 0`)
	ms := m.managers()
	byName := map[string]*Manager{}
	for _, x := range ms {
		byName[x.Name()] = x
	}
	if byName["brew"] == nil || byName["npm"] == nil {
		t.Fatalf("managers = %v", byName)
	}
	got, err := byName["brew"].Argv("install", "jq", "")
	if err != nil || !slices.Equal(got, []string{"brew", "install", "jq"}) {
		t.Fatalf("Argv = %v, %v", got, err)
	}
	if _, err := byName["npm"].Argv("install", "x", ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a missing {version}: err = %v, want ErrInvalid", err)
	}
	if _, err := byName["brew"].Argv("remove", "jq", ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("an unknown action: err = %v, want ErrInvalid", err)
	}
}

func TestManagerSearch(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		goos    string
		program string
		body    string
		out     string
		query   string
		want    []Package
	}{
		{"brew json with URLs", "darwin", "brew", `case "$1" in --prefix) echo /opt/fake;; info) [ "$3" = himalaya ] && /bin/cat "$FAKE_DIR/.out/x" || exit 1;; esac`,
			`{"formulae":[{"name":"himalaya","versions":{"stable":"3.0.0"},"urls":{"stable":{"url":"https://github.com/pimalaya/himalaya/archive/v3.0.0.tar.gz"}},"homepage":"https://pimalaya.org"}]}`,
			"himalaya", []Package{{Manager: "brew", Name: "himalaya", Version: "3.0.0",
				URLs: []string{"https://github.com/pimalaya/himalaya/archive/v3.0.0.tar.gz", "https://pimalaya.org"}}}},
		{"brew does not have it", "darwin", "brew", `case "$1" in --prefix) echo /opt/fake;; *) exit 1;; esac`, "", "nope", nil},
		{"apt policy", "linux", "apt-cache", `/bin/cat "$FAKE_DIR/.out/x"`,
			"ffmpeg:\n  Installed: (none)\n  Candidate: 7:6.1.1-3ubuntu5\n", "ffmpeg",
			[]Package{{Manager: "apt", Name: "ffmpeg", Version: "7:6.1.1-3ubuntu5"}}},
		{"apt has no candidate", "linux", "apt-cache", `/bin/cat "$FAKE_DIR/.out/x"`,
			"ffmpeg:\n  Installed: (none)\n  Candidate: (none)\n", "ffmpeg", nil},
		{"cargo gives a near name", "darwin", "cargo", `[ "$1" = search ] && /bin/cat "$FAKE_DIR/.out/x"; exit 0`,
			"ripgrep_all = \"0.10.6\"    # rga\n", "ripgrep", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			m := newMachine(t)
			m.goos = tt.goos
			m.bin.File("x", tt.out)
			m.bin.Program(tt.program, tt.body)
			if tt.program == "apt-cache" {
				m.bin.Program("dpkg", "exit 0")
			}
			ms := m.managers()
			if len(ms) != 1 {
				t.Fatalf("managers = %d, want 1", len(ms))
			}
			got, err := ms[0].Search(t.Context(), tt.query)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("Search =\n%+v\nwant\n%+v", got, tt.want)
			}
		})
	}
}

func TestManagerInstallNeedsRoot(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.goos = "linux"
	m.bin.Program("dpkg", "exit 0")
	m.bin.Program("apt-get", `echo "$*" >"$FAKE_DIR/.out/apt-get"`)
	ms := m.managers()
	if err := ms[0].Install(t.Context(), "gimp", ""); !errors.Is(err, ErrNeedsRoot) {
		t.Fatalf("err = %v, want ErrNeedsRoot", err)
	}
	if _, err := os.Stat(filepath.Join(m.bin.Path(), ".out", "apt-get")); err == nil {
		t.Fatal("apt-get ran")
	}
}

func newMachine(t *testing.T) *machine {
	t.Helper()
	return &machine{t: t, bin: fakebin.New(t), home: t.TempDir(), env: map[string]string{}, goos: "darwin"}
}

func (m *machine) managers() []*Manager {
	m.t.Helper()
	r, err := Load(nil, "")
	if err != nil {
		m.t.Fatal(err)
	}
	ms, err := r.Detect(context.Background(), Env{Home: m.home, Path: []string{m.bin.Path()}, GOOS: m.goos,
		Getenv: func(k string) string { return m.env[k] }})
	if err != nil {
		m.t.Fatal(err)
	}
	return ms
}

// file makes a file with mode 0755 and its folders.
func (m *machine) file(p string) string {
	m.t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		m.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
		m.t.Fatal(err)
	}
	return p
}

func (m *machine) link(target, p string) string {
	m.t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		m.t.Fatal(err)
	}
	if err := os.Symlink(target, p); err != nil {
		m.t.Fatal(err)
	}
	return p
}

func fmtMise(data string) string {
	return `{"github:slingdata-io/sling-cli":[{"version":"1.6.8","install_path":"` + data + `/installs/github-slingdata-io-sling-cli/1.6.8"}]}`
}
