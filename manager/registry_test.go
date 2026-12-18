package manager

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/trebi-ai/agent-toolbed/internal/fakebin"
)

func TestMain(m *testing.M) { fakebin.Main(m) }

func TestBuiltinFilesLoad(t *testing.T) {
	t.Parallel()
	r, err := Load(nil, "")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range r.Files() {
		names = append(names, f.Name)
	}
	slices.Sort(names)
	want := []string{"apk", "apt", "brew", "bun", "cargo", "chocolatey", "dnf", "gem", "go", "mise", "nix", "npm", "pacman", "pipx", "pnpm", "scoop", "uv", "nvm", "winget"}
	slices.Sort(want)
	if !slices.Equal(names, want) {
		t.Fatalf("names = %v, want %v", names, want)
	}
	if r.Files()[0].Kind != KindLanguage || r.Files()[len(r.Files())-1].Kind != KindSystem {
		t.Fatalf("order: %s first, %s last", r.Files()[0].Name, r.Files()[len(r.Files())-1].Name)
	}
}

func TestUserFileReplacesBuiltin(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	user := "name: brew\nplatforms: [darwin]\nkind: system\ndetect: brew --prefix\nlist: {cmd: brew list --versions, parse: {format: regex, pattern: '^(?P<name>\\S+) (?P<version>\\S+)'}}\n"
	if err := os.WriteFile(filepath.Join(dir, "brew.yaml"), []byte(user), 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := Load(nil, dir)
	if err != nil {
		t.Fatal(err)
	}
	var brews []File
	for _, f := range r.Files() {
		if f.Name == "brew" {
			brews = append(brews, f)
		}
	}
	if len(brews) != 1 || brews[0].List.Cmd != "brew list --versions" {
		t.Fatalf("brew files = %+v", brews)
	}
}

func TestParseFileRejects(t *testing.T) {
	t.Parallel()
	for name, data := range map[string]string{
		"unknown key":         "name: x\nplatforms: [linux]\nkind: system\ndetect: x\nfoo: 1\n",
		"unknown placeholder": "name: x\nplatforms: [linux]\nkind: system\ndetect: x {nope}\n",
		"bad kind":            "name: x\nplatforms: [linux]\nkind: other\ndetect: x\n",
		"regex with no group": "name: x\nplatforms: [linux]\nkind: system\ndetect: x\nlist: {cmd: x, parse: {format: regex}}\n",
	} {
		if _, err := ParseFile([]byte(data)); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", name, err)
		}
	}
}

func TestDetectSkipsAbsentAndOtherSystems(t *testing.T) {
	t.Parallel()
	bin := fakebin.New(t)
	bin.Program("brew", `[ "$1" = --prefix ] && echo /opt/fake`)
	bin.Program("dpkg", `exit 0`)
	r, err := Load(nil, "")
	if err != nil {
		t.Fatal(err)
	}
	ms, err := r.Detect(context.Background(), Env{Path: []string{bin.Path()}, GOOS: "darwin", Home: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) != 1 || ms[0].Name() != "brew" || ms[0].vars["prefix"] != "/opt/fake" {
		t.Fatalf("managers = %v", ms)
	}
}

func TestLoadKeepsGoodUserFiles(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "bad.yaml"), []byte("name: [\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := Load(nil, dir)
	if err == nil || !strings.Contains(err.Error(), "bad.yaml") || r == nil || len(r.Files()) == 0 {
		t.Fatalf("registry %v, err %v", r, err)
	}
}

func TestReservedHarnessesName(t *testing.T) {
	t.Parallel()
	data := []byte("name: harnesses\nplatforms: [linux]\nkind: system\ndetect: x\n")
	if _, err := ParseFile(data); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ParseFile err = %v, want ErrInvalid", err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "harnesses.yaml"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := Load(nil, dir)
	if err == nil || !strings.Contains(err.Error(), "harnesses.yaml") || r == nil {
		t.Fatalf("Load = %v, %v", r, err)
	}
	for _, f := range r.Files() {
		if f.Name == "harnesses" {
			t.Fatal("the reserved manager file was loaded")
		}
	}
}
