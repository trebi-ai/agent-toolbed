package toolbed

import (
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const sourceMiseLock = `lockfile_version = 5

[[tools."aqua:jqlang/jq"]]
version = "1.7.1"
backend = "aqua:jqlang/jq"

[tools."aqua:jqlang/jq"."platforms.macos-arm64"]
checksum = "sha256:` + sum1 + `"
url = "https://example.com/jq-macos-arm64"

[tools."aqua:jqlang/jq"."platforms.linux-x64"]
checksum = "sha256:` + sum1 + `"
url = "https://example.com/jq-linux-amd64"

[[tools."github:pimalaya/himalaya"]]
version = "1.2.0"
backend = "github:pimalaya/himalaya"

[tools."github:pimalaya/himalaya"."platforms.macos-arm64"]
checksum = "sha256:` + sum2 + `"
url = "https://example.com/himalaya.aarch64-darwin.tgz"
`

func TestLockToolsSourceOrder(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		config string
		tool   string
		want   LockEntry
	}{
		{"from wins", "rg: {from: \"cargo:ripgrep\"}", "rg",
			LockEntry{Version: "14.1.0", Source: "cargo:ripgrep", Bins: []string{"rg"}}},
		{"cargo template", "tauri-cli:", "tauri-cli",
			LockEntry{Version: "2.12.1", Source: "cargo:tauri-cli@2.12.1", Bins: []string{"cargo-tauri"}}},
		{"brew formula with a GitHub URL", "himalaya:", "himalaya",
			LockEntry{Version: "1.2.0", Source: "github:pimalaya/himalaya", Bins: []string{"himalaya"},
				Assets: map[Platform]Asset{DarwinARM64: {URL: "https://example.com/himalaya.aarch64-darwin.tgz", SHA256: sum2}}}},
		{"brew formula and a registry hit", "jq:", "jq",
			LockEntry{Version: "1.7.1", Source: "aqua:jqlang/jq", Bins: []string{"jq"}, Assets: map[Platform]Asset{
				DarwinARM64: {URL: "https://example.com/jq-macos-arm64", SHA256: sum1},
				LinuxAMD64:  {URL: "https://example.com/jq-linux-amd64", SHA256: sum1}}}},
		{"nothing gives system", "imagemagick:", "imagemagick",
			LockEntry{Version: "7.1.1-41", Source: "system", Bins: []string{"convert", "magick"}, System: map[string]string{"brew": "imagemagick"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			m := newSourceMachine(t)
			m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ntools:\n  "+tt.config+"\n")
			rep, err := m.open(Options{}).LockTools(t.Context(), LockOptions{})
			if err != nil {
				t.Fatal(err)
			}
			lock, err := LoadLock(filepath.Join(m.home, "toolbed.lock"))
			if err != nil {
				t.Fatal(err)
			}
			got, _ := lock.Entry(tt.tool)
			slices.Sort(got.Bins)
			if !equalEntry(got, tt.want) {
				t.Fatalf("entry =\n%+v\nwant\n%+v\nreport %+v", got, tt.want, rep)
			}
			if len(rep.Changes) != 1 || rep.Changes[0].Source != tt.want.Source {
				t.Fatalf("changes = %+v", rep.Changes)
			}
		})
	}
}

func TestLockToolsRawGithubWarns(t *testing.T) {
	t.Parallel()
	for _, listed := range []bool{false, true} {
		m := newSourceMachine(t)
		if listed {
			m.miseBin.File("registry.himalaya", "github:pimalaya/himalaya aqua:pimalaya/himalaya cargo:himalaya\n")
		}
		m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ntools:\n  himalaya: {from: \"github:pimalaya/himalaya\"}\n")
		rep, err := m.open(Options{}).LockTools(t.Context(), LockOptions{DryRun: true})
		if err != nil {
			t.Fatal(err)
		}
		warned := slices.ContainsFunc(rep.Warnings, func(w string) bool {
			return strings.Contains(w, "github:pimalaya/himalaya is not in a registry")
		})
		if warned == listed {
			t.Fatalf("listed %v: warnings %v", listed, rep.Warnings)
		}
		if len(rep.Changes) != 1 || rep.Changes[0].Platforms != 1 {
			t.Fatalf("changes = %+v", rep.Changes)
		}
	}
}

func TestLockToolsLatest(t *testing.T) {
	t.Parallel()
	m := newSourceMachine(t)
	m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ntools:\n  yq: {from: \"aqua:jqlang/jq\"}\n")
	rep, err := m.open(Options{}).LockTools(t.Context(), LockOptions{Platforms: []Platform{DarwinARM64}})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Changes) != 1 || rep.Changes[0].To != "1.7.1" {
		t.Fatalf("report = %+v", rep)
	}
	if !strings.Contains(m.out("mise.argv"), "lock --platform macos-arm64") {
		t.Fatalf("mise calls = %q", m.out("mise.argv"))
	}
}

// newSourceMachine adds himalaya to Homebrew with a GitHub URL, a cargo
// with tauri-cli, and a fake mise that locks jq and himalaya.
func newSourceMachine(t *testing.T) *fakeMachine {
	t.Helper()
	m := newFakeMachine(t)
	m.fakeMise(sourceMiseLock)
	m.miseBin.File("registry.jq", "aqua:jqlang/jq\n")
	m.exe(filepath.Join(m.prefix, "Cellar", "himalaya/1.2.0/bin/himalaya"))
	m.symlink("../Cellar/himalaya/1.2.0/bin/himalaya", filepath.Join(m.prefix, "bin", "himalaya"))
	m.bin.File("brew.json", strings.Replace(fakeBrewJSON, "[\n", "[\n {\"name\":\"himalaya\",\"installed\":[{\"version\":\"1.2.0\"}]},\n", 1))
	m.bin.File("search-himalaya.json", `{"formulae":[{"name":"himalaya","versions":{"stable":"3.0.0"},
 "urls":{"stable":{"url":"https://github.com/pimalaya/himalaya/archive/refs/tags/v3.0.0.tar.gz"}},
 "bottle":{"stable":{"root_url":"https://ghcr.io/v2/homebrew/core"}}}]}`)
	m.bin.File("search-jq.json", `{"formulae":[{"name":"jq","versions":{"stable":"1.7.1"},"homepage":"https://jqlang.org/"}]}`)
	m.bin.File("search-imagemagick.json", `{"formulae":[{"name":"imagemagick","versions":{"stable":"7.1.1-41"}}]}`)
	m.bin.Program("brew", `case "$1 $2" in
--prefix*) echo '`+m.prefix+`';;
"info --json=v2") if [ "$3" = --installed ]; then /bin/cat "$FAKE_DIR/.out/brew.json"
  elif [ -f "$FAKE_DIR/.out/search-$3.json" ]; then /bin/cat "$FAKE_DIR/.out/search-$3.json"; else exit 1; fi;;
*) exit 1;;
esac`)
	cargoBin := filepath.Join(m.user, ".cargo", "bin")
	m.exe(filepath.Join(cargoBin, "cargo-tauri"))
	m.bin.File("cargo-list", "tauri-cli v2.12.1:\n    cargo-tauri\n")
	m.bin.Program("cargo", `case "$1" in --version) echo cargo 1.90.0;; install) /bin/cat "$FAKE_DIR/.out/cargo-list";; *) exit 1;; esac`)
	m.path = append(m.path, cargoBin)
	return m
}

func equalEntry(a, b LockEntry) bool {
	return a.Version == b.Version && a.Source == b.Source && slices.Equal(a.Bins, b.Bins) &&
		maps.Equal(a.Assets, b.Assets) && maps.Equal(a.System, b.System)
}
