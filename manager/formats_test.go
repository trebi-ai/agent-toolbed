package manager

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

const wingetExport = `{
  "$schema": "https://aka.ms/winget-packages.schema.2.0.json",
  "CreationDate": "2026-12-08T10:00:00.000-00:00",
  "Sources": [{
    "Packages": [
      {"PackageIdentifier": "GitHub.cli", "Version": "2.106.1"},
      {"PackageIdentifier": "ImageMagick.ImageMagick", "Version": "7.1.2.8"}
    ],
    "SourceDetails": {"Name": "winget", "Identifier": "Microsoft.Winget.Source_8wekyb3d8bbwe"}
  }]
}`

func TestParseWingetExport(t *testing.T) {
	t.Parallel()
	got, err := parseWingetExport(strings.NewReader(wingetExport))
	want := []Package{{Name: "GitHub.cli", Version: "2.106.1"}, {Name: "ImageMagick.ImageMagick", Version: "7.1.2.8"}}
	if err != nil || !slices.EqualFunc(got, want, func(a, b Package) bool { return a.Name == b.Name && a.Version == b.Version }) {
		t.Fatalf("parse = %+v, %v", got, err)
	}
	if _, err := parseWingetExport(strings.NewReader("{")); !errors.Is(err, ErrInvalid) {
		t.Fatalf("broken JSON: err = %v", err)
	}
}

func TestParseScoopApps(t *testing.T) {
	t.Parallel()
	fsys := fstest.MapFS{
		"jq/current/manifest.json":    {Data: []byte(`{"version": "1.6"}`)},
		"git/current/manifest.json":   {Data: []byte(`{"version": "2.38.1.windows.1"}`)},
		"scoop/current/manifest.json": {Data: []byte(`{"version": "0.5"}`)},
		"bad/current/manifest.json":   {Data: []byte(`{`)},
		"empty/1.0/x.exe":             {Data: []byte("x")},
	}
	got, err := parseScoopApps(fsys)
	if err != nil || len(got) != 2 || got[0].Name != "git" || got[0].Version != "2.38.1.windows.1" || got[1].Name != "jq" || got[1].Version != "1.6" {
		t.Fatalf("parse = %+v, %v", got, err)
	}
}

func TestParsePipe(t *testing.T) {
	t.Parallel()
	got, err := parsePipe(strings.NewReader("jq|1.6\r\n\r\n"))
	if err != nil || len(got) != 1 || got[0].Name != "jq" || got[0].Version != "1.6" {
		t.Fatalf("parse = %+v, %v", got, err)
	}
	if _, err := parsePipe(strings.NewReader("jq 1.6\n")); !errors.Is(err, ErrInvalid) {
		t.Fatalf("no |: err = %v", err)
	}
}

func TestManagerFilesWindows(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.goos = "windows"
	tmp := filepath.Join(m.home, "tmp")
	scoop := filepath.Join(m.home, "scoop")
	m.env["TEMP"], m.env["LOCALAPPDATA"] = tmp, filepath.Join(m.home, "AppData", "Local")
	m.file(filepath.Join(scoop, "apps", "scoop", "current", "bin", "scoop.ps1"))
	if err := os.MkdirAll(filepath.Join(scoop, "apps", "jq", "current"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scoop, "apps", "jq", "current", "manifest.json"), []byte(`{"version":"1.6"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	m.bin.File("export.json", wingetExport)
	m.bin.Program("winget", `case "$1" in --version) echo v1.12;; export) /bin/mkdir -p "$(/usr/bin/dirname "$3")"; /bin/cat "$FAKE_DIR/.out/export.json" >"$3";; esac`)
	m.bin.Program("choco", `case "$1" in --version) echo 2.4.0;; list) printf 'git|2.47.0\n';; *) echo "$*" >"$FAKE_DIR/.out/choco.argv";; esac`)
	byName := map[string]*Manager{}
	for _, x := range m.managers() {
		byName[x.Name()] = x
	}
	want := map[string]Package{
		"winget":     {Manager: "winget", Name: "GitHub.cli", Version: "2.106.1"},
		"scoop":      {Manager: "scoop", Name: "jq", Version: "1.6", Path: filepath.Join(scoop, "apps", "jq", "1.6")},
		"chocolatey": {Manager: "chocolatey", Name: "git", Version: "2.47.0"},
	}
	for name, w := range want {
		mg := byName[name]
		if mg == nil {
			t.Fatalf("%s is not detected; managers %v", name, byName)
		}
		pkgs, err := mg.List(t.Context())
		if err != nil || len(pkgs) == 0 || pkgs[0].Manager != w.Manager || pkgs[0].Name != w.Name || pkgs[0].Version != w.Version || pkgs[0].Path != w.Path {
			t.Errorf("%s: list = %+v, %v", name, pkgs, err)
		}
	}
	argv, err := byName["winget"].Argv("install", "GitHub.cli", "2.106.1")
	if err != nil || strings.Join(argv, " ") != "winget install --id GitHub.cli --exact --version 2.106.1 --scope user --silent --accept-package-agreements --accept-source-agreements --disable-interactivity" {
		t.Fatalf("winget install = %q, %v", argv, err)
	}
	if argv, _ := byName["scoop"].Argv("install", "jq", "1.6"); strings.Join(argv, " ") != "scoop install jq@1.6" {
		t.Fatalf("scoop install = %q", argv)
	}
	if byName["scoop"].File().PinsVersion != PinsPartial || byName["winget"].File().PinsVersion != PinsTrue {
		t.Fatal("pins_version")
	}
	if err := byName["chocolatey"].Install(t.Context(), "git", "2.47.0"); !errors.Is(err, ErrNeedsRoot) {
		t.Fatalf("choco install: err = %v, want ErrNeedsRoot", err)
	}
	if _, err := os.Stat(filepath.Join(m.bin.Path(), ".out", "choco.argv")); err == nil {
		t.Fatal("choco install ran")
	}
	// A portable winget package: the folder name has a source suffix, and
	// case does not count.
	exe := m.file(filepath.Join(m.env["LOCALAPPDATA"], "Microsoft", "WinGet", "Packages", "GitHub.cli_Microsoft.Winget.Source_8wekyb3d8bbwe", "bin", "gh.exe"))
	pk, ok, err := byName["winget"].Owner(t.Context(), strings.ToUpper(exe[:1])+exe[1:])
	if err != nil || !ok || pk.Name != "GitHub.cli" || pk.Version != "2.106.1" {
		t.Fatalf("Owner = %+v, %v, %v", pk, ok, err)
	}
}

func TestOwnerOfScoopShim(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.goos = "windows"
	// The real path of the temp folder (macOS: /private/var), as scoop
	// gives real paths.
	home, err := filepath.EvalSymlinks(m.home)
	if err != nil {
		t.Fatal(err)
	}
	m.home = home
	scoop := filepath.Join(m.home, "scoop")
	m.file(filepath.Join(scoop, "apps", "scoop", "current", "bin", "scoop.ps1"))
	target := m.file(filepath.Join(scoop, "apps", "jq", "1.6", "jq.exe"))
	if err := os.WriteFile(filepath.Join(scoop, "apps", "jq", "1.6", "manifest.json"), []byte(`{"version":"1.6"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	m.link("1.6", filepath.Join(scoop, "apps", "jq", "current"))
	shim := m.file(filepath.Join(scoop, "shims", "jq.exe"))
	side := "path = \"" + filepath.Join(scoop, "apps", "jq", "current", "jq.exe") + "\"\n"
	if err := os.WriteFile(filepath.Join(scoop, "shims", "jq.shim"), []byte(side), 0o600); err != nil {
		t.Fatal(err)
	}
	pk, ok, err := OwnerOf(t.Context(), m.managers(), shim)
	if err != nil || !ok || pk.Manager != "scoop" || pk.Name != "jq" || pk.Version != "1.6" {
		t.Fatalf("OwnerOf = %+v, %v, %v (target %s)", pk, ok, err, target)
	}
}

func TestFileFormatWindowsKeys(t *testing.T) {
	t.Parallel()
	f, err := ParseFile([]byte("name: x\nplatforms: [windows]\nkind: system\ndetect: {file: '{home}/x'}\npins_version: partial\n" +
		"list: {cmd: x, file: '{home}/out.json', parse: {format: winget-export}}\n"))
	if err != nil || f.Detect.File != "{home}/x" || f.PinsVersion != PinsPartial || f.List.File == "" {
		t.Fatalf("ParseFile = %+v, %v", f, err)
	}
	for name, text := range map[string]string{
		"bad pins":    "name: x\nplatforms: [windows]\nkind: system\ndetect: x\npins_version: maybe\n",
		"detect key":  "name: x\nplatforms: [windows]\nkind: system\ndetect: {path: x}\n",
		"no detect":   "name: x\nplatforms: [windows]\nkind: system\n",
		"bad var ref": "name: x\nplatforms: [windows]\nkind: system\ndetect: {file: '{nope}'}\n",
	} {
		if _, err := ParseFile([]byte(text)); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}
