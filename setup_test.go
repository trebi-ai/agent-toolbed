package toolbed

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trebi-ai/agent-toolbed/internal/fileedit"
)

func TestSetup(t *testing.T) {
	t.Parallel()
	user, home := t.TempDir(), t.TempDir()
	getenv := func(k string) string {
		if k == "SHELL" {
			return "/bin/bash"
		}
		return ""
	}
	rep, err := setupBed(t, home, user, getenv).Setup(t.Context(), SetupOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Managers) == 0 || rep.Managers[0] != "brew" || rep.DryRun {
		t.Fatalf("report = %+v", rep)
	}
	if len(rep.Hooks) == 0 || rep.Hooks[0].Target != "bash" || rep.Hooks[0].State != "installed" {
		t.Fatalf("hooks = %+v", rep.Hooks)
	}
	if len(rep.Bin.Linked) != 1 || rep.Bin.Linked[0] != "jq" {
		t.Fatalf("bin = %+v", rep.Bin)
	}
	for _, p := range []string{filepath.Join(home, "bin"), filepath.Join(home, "backups"), filepath.Join(home, "cache")} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
	if n, _ := (fileedit.Block{}).Count([]byte(readTestText(t, filepath.Join(user, ".bashrc")))); n != 1 {
		t.Fatalf("bashrc has %d blocks", n)
	}

	user2, home2 := t.TempDir(), filepath.Join(t.TempDir(), "home")
	writeTestText(t, filepath.Join(home2, "toolbed.yaml"), "version: 1\ntools:\n  jq:\n")
	rep, err = setupBed(t, home2, user2, getenv).Setup(t.Context(), SetupOptions{DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if !rep.DryRun || len(rep.Bin.Linked) == 0 {
		t.Fatalf("dry report = %+v", rep)
	}
	if _, err := os.Stat(filepath.Join(user2, ".bashrc")); err == nil {
		t.Fatal("a dry run wrote .bashrc")
	}
	if _, err := os.Stat(filepath.Join(home2, "bin")); err == nil {
		t.Fatal("a dry run wrote bin")
	}
}

func writeTestText(t *testing.T, p, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readTestText(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func setupBed(t *testing.T, home, user string, getenv func(string) string) *Bed {
	t.Helper()
	m := newFakeMachine(t)
	writeTestText(t, filepath.Join(home, "toolbed.yaml"), "version: 1\ntools:\n  jq:\n")
	b, err := Open(t.Context(), Options{Home: home, UserHome: user, Path: strings.Join(m.path, string(os.PathListSeparator)),
		Getenv: getenv, Mise: m.mise, Platform: DarwinARM64, HTTPClient: &http.Client{Transport: noNetwork{t}}})
	if err != nil {
		t.Fatal(err)
	}
	return b
}
