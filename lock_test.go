package toolbed

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLockRoundTrip(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "toolbed.lock")
	l, err := LoadLock(p)
	if err != nil {
		t.Fatal(err)
	}
	sha := strings.Repeat("3f", 32)
	l.Set("sling", LockEntry{Version: "1.6.8", Source: "github:slingdata-io/sling-cli", Bins: []string{"sling"},
		Assets: map[Platform]Asset{
			LinuxAMD64:  {URL: "https://example.com/sling_linux_amd64.tar.gz", SHA256: sha},
			DarwinARM64: {URL: "https://example.com/sling_darwin_arm64.tar.gz", SHA256: sha},
		}})
	l.Set("imagemagick", LockEntry{Version: "7.1.1-41", Source: "system", Bins: []string{"magick", "convert"},
		System: map[string]string{"brew": "imagemagick", "apt": "imagemagick"}})
	if err := l.Save(); err != nil {
		t.Fatal(err)
	}
	first := readFile(t, p)
	want := `version: 1
tools:
  imagemagick:
    version: 7.1.1-41
    source: system
    bins: [magick, convert]
    system: {apt: imagemagick, brew: imagemagick}
  sling:
    version: 1.6.8
    source: github:slingdata-io/sling-cli
    bins: [sling]
    assets:
      darwin-arm64: {url: 'https://example.com/sling_darwin_arm64.tar.gz', sha256: ` + sha + `}
      linux-amd64: {url: 'https://example.com/sling_linux_amd64.tar.gz', sha256: ` + sha + `}
`
	if first != want {
		t.Fatalf("lock =\n%s\nwant\n%s", first, want)
	}
	again, err := LoadLock(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := again.Save(); err != nil {
		t.Fatal(err)
	}
	if readFile(t, p) != first {
		t.Fatal("a second save changed the bytes")
	}
	if !again.Delete("sling") || again.Delete("sling") {
		t.Fatal("Delete")
	}
}

func TestLockRejects(t *testing.T) {
	t.Parallel()
	tests := map[string]string{
		"bad platform":    "version: 1\ntools:\n  x:\n    version: 1.0.0\n    assets:\n      plan9-amd64: {url: u, sha256: " + strings.Repeat("a", 64) + "}\n",
		"short sha256":    "version: 1\ntools:\n  x:\n    version: 1.0.0\n    assets:\n      linux-amd64: {url: u, sha256: " + strings.Repeat("a", 63) + "}\n",
		"unknown backend": "version: 1\ntools:\n  x:\n    version: 1.0.0\n    source: brew:x\n",
		"version 2":       "version: 2\ntools: {}\n",
		"unknown key":     "version: 1\ntools:\n  x:\n    installed_by: brew\n",
	}
	for name, text := range tests {
		if _, err := LoadLock(writeTemp(t, "toolbed.lock", text)); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", name, err)
		}
	}
}

func TestLockEntrySkillOnly(t *testing.T) {
	t.Parallel()
	sha := "sha256:" + strings.Repeat("ab", 32)
	text := "version: 1\ntools:\n  x:\n    skills: {x: \"" + sha + "\"}\n"
	l, err := LoadLock(writeTemp(t, "toolbed.lock", text))
	if err != nil {
		t.Fatalf("skill-only entry: %v", err)
	}
	if e, ok := l.Entry("x"); !ok || e.Skills["x"].SHA256 != sha {
		t.Fatalf("entry = %+v, %v", e, ok)
	}
	if _, err := LoadLock(writeTemp(t, "toolbed.lock", "version: 1\ntools:\n  x: {}\n")); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty entry err = %v, want ErrInvalid", err)
	}
}

func TestLockSkillFormat(t *testing.T) {
	t.Parallel()
	tests := map[string]string{
		"bad hash":     "version: 1\ntools:\n  tool:\n    skills: {s: \"sha256:xyz\"}\n",
		"short commit": "version: 1\ntools:\n  tool:\n    skills: {s: {sha256: \"" + "sha256:" + strings.Repeat("a", 64) + "\", commit: abc}}\n",
	}
	for name, text := range tests {
		_, err := LoadLock(writeTemp(t, "toolbed.lock", text))
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "tool") {
			t.Errorf("%s: err = %v, want ErrInvalid with the tool name", name, err)
		}
	}
}

func TestMergeLockSkills(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	sha := "sha256:" + strings.Repeat("cd", 32)
	commit := strings.Repeat("ab", 20)
	m.write(filepath.Join(m.home, "toolbed.lock"), "version: 1\ntools: {}\n")
	b := m.open(Options{})
	text := []byte("version: 1\ntools:\n  humanizer:\n    skills:\n      humanizer: {sha256: \"" + sha + "\", commit: " + commit + "}\n")
	res, err := b.MergeLock(t.Context(), text)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Added) != 1 || res.Added[0].Tool != "humanizer" {
		t.Fatalf("merge = %+v", res)
	}
	l, err := LoadLock(filepath.Join(m.home, "toolbed.lock"))
	if err != nil {
		t.Fatal(err)
	}
	e, ok := l.Entry("humanizer")
	if !ok || e.Skills["humanizer"].SHA256 != sha || e.Skills["humanizer"].Commit != commit {
		t.Fatalf("entry = %+v, %v", e, ok)
	}
	lt, err := b.LockText([]string{"humanizer"})
	if err != nil || !strings.Contains(string(lt), sha) {
		t.Fatalf("LockText = %s, %v", lt, err)
	}
}

func TestParseSource(t *testing.T) {
	t.Parallel()
	tests := []struct {
		in               string
		ok               bool
		backend, name, v string
	}{
		{"github:slingdata-io/sling-cli", true, "github", "slingdata-io/sling-cli", ""},
		{"aqua:cli/cli", true, "aqua", "cli/cli", ""},
		{"go:github.com/rhysd/actionlint/cmd/actionlint@v1.7.12", true, "go", "github.com/rhysd/actionlint/cmd/actionlint", "v1.7.12"},
		{"cargo:tauri-cli@2.12.1", true, "cargo", "tauri-cli", "2.12.1"},
		{"npm:@anthropic-ai/claude-code@2.0.1", true, "npm", "@anthropic-ai/claude-code", "2.0.1"},
		{"npm:@scope/pkg", true, "npm", "@scope/pkg", ""},
		{"pypi:ruff@0.6.9", true, "pypi", "ruff", "0.6.9"},
		{"conda:ffmpeg", true, "conda", "ffmpeg", ""},
		{"system", true, "system", "", ""},
		{"brew:x", false, "", "", ""},
		{"cargo:", false, "", "", ""},
		{"github:noslash", false, "", "", ""},
		{"jq", false, "", "", ""},
		{"cargo:x@", false, "", "", ""},
	}
	for _, tt := range tests {
		s, err := ParseSource(tt.in)
		if tt.ok != (err == nil) {
			t.Errorf("%q: err = %v", tt.in, err)
			continue
		}
		if !tt.ok {
			if !errors.Is(err, ErrInvalid) {
				t.Errorf("%q: err = %v, want ErrInvalid", tt.in, err)
			}
			continue
		}
		if s.Backend() != tt.backend || s.Name() != tt.name || s.Version() != tt.v {
			t.Errorf("%q: %s %s %s", tt.in, s.Backend(), s.Name(), s.Version())
		}
	}
	if !Source("system").System() || Source("system").UserSpace() || !Source("go:x").UserSpace() {
		t.Error("System or UserSpace")
	}
}

func TestPlatforms(t *testing.T) {
	t.Parallel()
	if len(Platforms()) != 6 {
		t.Fatal("six platforms")
	}
	if _, err := ParsePlatform(string(CurrentPlatform())); err != nil {
		t.Fatal(err)
	}
	if _, err := ParsePlatform("linux"); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
}

func TestMergeLock(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	here := "version: 1\ntools:\n  jq:\n    version: \"1.7\"\n    source: system\n"
	if err := os.WriteFile(filepath.Join(home, "toolbed.lock"), []byte(here), 0o600); err != nil {
		t.Fatal(err)
	}
	other := []byte("version: 1\ntools:\n  jq:\n    version: \"1.6\"\n  sling:\n    version: 1.6.8\n    source: github:slingdata-io/sling-cli\n")
	for _, dry := range []bool{true, false} {
		b, err := Open(t.Context(), Options{Home: home, DryRun: dry})
		if err != nil {
			t.Fatal(err)
		}
		m, err := b.MergeLock(t.Context(), other)
		if err != nil {
			t.Fatal(err)
		}
		if len(m.Added) != 1 || m.Added[0].Tool != "sling" || len(m.Differs) != 1 || m.Differs[0] != (LockDiff{Tool: "jq", Here: "1.7", Other: "1.6"}) {
			t.Fatalf("dry %v: merge = %+v", dry, m)
		}
		text := readFile(t, filepath.Join(home, "toolbed.lock"))
		if dry != !strings.Contains(text, "sling") || !strings.Contains(text, `version: "1.7"`) {
			t.Fatalf("dry %v: lock =\n%s", dry, text)
		}
		got, err := b.LockText([]string{"sling", "nope"})
		if err != nil {
			t.Fatal(err)
		}
		if !dry && (!strings.Contains(string(got), "sling:") || strings.Contains(string(got), "jq")) {
			t.Fatalf("lock text =\n%s", got)
		}
	}
	b, err := Open(t.Context(), Options{Home: home})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.MergeLock(t.Context(), []byte("version: 2\n")); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad text: err = %v", err)
	}
}
