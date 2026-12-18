package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	toolbed "github.com/trebi-ai/agent-toolbed"
	"github.com/trebi-ai/agent-toolbed/setpack"
)

func cliSetData(t *testing.T, name, cfg, lock string) []byte { //nolint:funcorder // test helper
	t.Helper()
	var buf bytes.Buffer
	w := setpack.NewWriter(&buf)
	if err := w.AddFile(setpack.ConfigName, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := w.AddFile(setpack.LockName, []byte(lock), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(setpack.Manifest{Format: setpack.Format, Name: name}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestCLIAddSetFile(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	path := filepath.Join(m.root, "demo.toolbed.tgz")
	data := cliSetData(t, "demo", "version: 1\ntools:\n  jq:\n    from: github:jqlang/jq\n",
		"version: 1\ntools:\n  jq:\n    version: 1.7.1\n    source: system\n    bins: [jq]\n")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := m.run("add", path, "--dry-run", "--json")
	if code != 0 {
		t.Fatalf("dry run code %d: %s %s", code, out, errOut)
	}
	var plan toolbed.SetPlan
	if err := json.Unmarshal([]byte(out), &plan); err != nil {
		t.Fatalf("plan json: %v\n%s", err, out)
	}
	if plan.Name != "demo" || plan.Origin != "a file" || plan.SHA256 == "" || len(plan.Tools) != 1 ||
		plan.Tools[0].Name != "jq" || !plan.Tools[0].Have || plan.Tools[0].Version != "1.7.1" {
		t.Fatalf("plan = %+v", plan)
	}
	if _, err := os.Stat(filepath.Join(m.root, "home", "sets", "demo")); !os.IsNotExist(err) {
		t.Fatalf("dry run wrote the set: %v", err)
	}
	code, out, errOut = m.run("add", path, "--yes")
	if code != 0 {
		t.Fatalf("add code %d: %s %s", code, out, errOut)
	}
	for _, want := range []string{"set demo", "from a file", "sha256", "jq", "you have them", "unpacked to", "include: [set:demo]", "sync"} {
		if !strings.Contains(out, want) {
			t.Fatalf("add stdout = %s, want %q", out, want)
		}
	}
	cfg, err := os.ReadFile(filepath.Join(m.root, "home", "toolbed.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(cfg), "set:demo") {
		t.Fatalf("config = %s", cfg)
	}
	if _, err := os.Stat(filepath.Join(m.root, "home", "sets", "demo", "toolbed.yaml")); err != nil {
		t.Fatal(err)
	}
	lock, err := toolbed.LoadLock(filepath.Join(m.root, "home", "toolbed.lock"))
	if err != nil {
		t.Fatal(err)
	}
	if e, ok := lock.Entry("jq"); !ok || e.Version != "1.7.1" {
		t.Fatalf("lock entry = %+v, %v", e, ok)
	}
	code, out, errOut = m.run("remove", "set:demo", "--yes")
	if code != 0 {
		t.Fatalf("remove code %d: %s %s", code, out, errOut)
	}
	if !strings.Contains(out, "removed set:demo") {
		t.Fatalf("remove stdout = %s", out)
	}
	if _, err := os.Stat(filepath.Join(m.root, "home", "sets", "demo")); !os.IsNotExist(err) {
		t.Fatalf("set folder stays: %v", err)
	}
	cfg, err = os.ReadFile(filepath.Join(m.root, "home", "toolbed.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(cfg), "set:demo") {
		t.Fatalf("config = %s", cfg)
	}
}

func TestCLIRemoveSet(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	home := filepath.Join(m.root, "home")
	for p, text := range map[string]string{
		filepath.Join(home, "toolbed.yaml"):                 "version: 1\ninclude: [set:team]\ntools:\n",
		filepath.Join(home, "sets", "team", "toolbed.yaml"): "version: 1\ntools:\n",
	} {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	code, out, errOut := m.run("remove", "set:team")
	if code != 0 {
		t.Fatalf("remove code %d: %s %s", code, out, errOut)
	}
	if !strings.Contains(out, "removed set:team") || !strings.Contains(out, "toolbed.yaml") {
		t.Fatalf("stdout = %s", out)
	}
	if _, err := os.Stat(filepath.Join(home, "sets", "team")); !os.IsNotExist(err) {
		t.Fatalf("set folder stays: %v", err)
	}
	cfg, err := os.ReadFile(filepath.Join(home, "toolbed.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(cfg), "set:team") {
		t.Fatalf("config = %s", cfg)
	}
	code, _, errOut = m.run("remove", "set:missing")
	if code != ExitError || !strings.Contains(errOut, "not found") {
		t.Fatalf("missing: code %d, stderr %q", code, errOut)
	}
}
