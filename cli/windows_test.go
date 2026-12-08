package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trebi-ai/agent-toolbed/internal/hook"
)

// registryValues is a fake of the Environment key of the registry.
type registryValues struct {
	vals  map[string]string
	kinds map[string]uint32
}

func (r *registryValues) Value(name string) (string, uint32, bool, error) {
	v, ok := r.vals[name]
	return v, r.kinds[name], ok, nil
}

func (r *registryValues) SetValue(name, val string, kind uint32) error {
	r.vals[name], r.kinds[name] = val, kind
	return nil
}

func (r *registryValues) DeleteValue(name string) error {
	delete(r.vals, name)
	delete(r.kinds, name)
	return nil
}

func TestSetupWindows(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	const before = `%USERPROFILE%\.local\bin;C:\Tools;`
	store := &registryValues{vals: map[string]string{"Path": before}, kinds: map[string]uint32{"Path": hook.RegExpandSZ}}
	m.goos, m.docs, m.userPath = "windows", filepath.Join(m.root, "docs"), store
	m.bin.Program("pwsh", "exit 0")
	profiles := []string{filepath.Join(m.docs, "PowerShell", "profile.ps1"), filepath.Join(m.docs, "WindowsPowerShell", "profile.ps1")}

	code, out, errOut := m.run("setup", "--dry-run")
	if code != 0 || store.vals["Path"] != before || !strings.Contains(out, `PATH      ✓ HKCU\Environment\Path: tools folder would be added at the end.`) {
		t.Fatalf("setup --dry-run: %d\n%s\n%s", code, out, errOut)
	}
	code, out, errOut = m.run("setup")
	if code != 0 || !strings.Contains(out, "Open a new terminal to use the tools.") {
		t.Fatalf("setup: %d\n%s\n%s", code, out, errOut)
	}
	// The empty entry keeps the old end, so uninstall gives the same bytes.
	if want := before + ";" + filepath.Join(m.root, "home", "bin"); store.vals["Path"] != want {
		t.Fatalf("user PATH = %q, want %q", store.vals["Path"], want)
	}
	for _, p := range profiles {
		if data, err := os.ReadFile(p); err != nil || !strings.Contains(string(data), "Invoke-Expression") {
			t.Fatalf("%s: %q, %v", p, data, err)
		}
	}
	if _, err := os.Stat(filepath.Join(m.root, "user", ".bashrc")); err == nil {
		t.Fatal("setup on Windows wrote .bashrc")
	}
	if code, out, _ = m.run("hook", "status", "--json"); code != 0 || !strings.Contains(out, `"target": "user-path"`) {
		t.Fatalf("hook status: %d\n%s", code, out)
	}
	if code, out, errOut = m.run("doctor"); !strings.Contains(out, "the tools folder is the last entry") {
		t.Fatalf("doctor: %d\n%s\n%s", code, out, errOut)
	}

	code, out, errOut = m.run("uninstall")
	if code != 0 || store.vals["Path"] != before || store.kinds["Path"] != hook.RegExpandSZ {
		t.Fatalf("uninstall: %d, PATH %q\n%s\n%s", code, store.vals["Path"], out, errOut)
	}
	for _, p := range profiles {
		if _, err := os.Stat(p); err == nil {
			t.Fatalf("%s stays after uninstall", p)
		}
	}
}

func TestEnvWindows(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.goos = "windows"
	m.env["SystemRoot"] = `C:\Windows`
	code, out, errOut := m.run("env", "--strict")
	want := `$env:Path = @('$TMP/home/bin', 'C:\Windows\System32', 'C:\Windows', 'C:\Windows\System32\Wbem', 'C:\Windows\System32\WindowsPowerShell\v1.0') -join [IO.Path]::PathSeparator`
	if code != 0 || strings.TrimSpace(out) != want {
		t.Fatalf("env --strict: %d\n%s\n%s", code, out, errOut)
	}
}
