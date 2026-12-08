package hook

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeValues is a registry key in memory.
type fakeValues struct {
	vals   map[string]string
	kinds  map[string]uint32
	writes int
}

func (f *fakeValues) Value(name string) (string, uint32, bool, error) {
	v, ok := f.vals[name]
	return v, f.kinds[name], ok, nil
}

func (f *fakeValues) SetValue(name, val string, kind uint32) error {
	f.vals[name], f.kinds[name] = val, kind
	f.writes++
	return nil
}

func (f *fakeValues) DeleteValue(name string) error {
	delete(f.vals, name)
	delete(f.kinds, name)
	f.writes++
	return nil
}

const testBin = `C:\Users\u\.agent-toolbed\bin`

func TestUserPathAppend(t *testing.T) {
	t.Parallel()
	store := newFakeValues()
	old := `%LOCALAPPDATA%\Microsoft\WindowsApps;C:\Users\u\scoop\shims;`
	store.vals["Path"], store.kinds["Path"] = old, RegExpandSZ
	p, backups, calls := newTestUserPath(t, store)
	changed, err := p.Append(testBin)
	if err != nil || !changed {
		t.Fatalf("Append = %v, %v", changed, err)
	}
	if want := old + `;%USERPROFILE%\.agent-toolbed\bin`; store.vals["Path"] != want || store.kinds["Path"] != RegExpandSZ {
		t.Fatalf("Path = %q (%d)", store.vals["Path"], store.kinds["Path"])
	}
	if b, _ := os.ReadFile(filepath.Join(backups, "2026-12-08T09-00-00", "HKCU-Environment-Path.txt")); string(b) != old {
		t.Fatalf("backup = %q", b)
	}
	if changed, err := p.Append(testBin + `\`); err != nil || changed || *calls != 1 {
		t.Fatalf("second Append = %v, %v; %d broadcasts", changed, err, *calls)
	}
	if last, _ := p.Last(testBin); !last {
		t.Fatal("the folder is not last")
	}
	// Remove gives back the old bytes, also the final ;.
	if changed, err := p.Remove(testBin); err != nil || !changed || store.vals["Path"] != old {
		t.Fatalf("Remove = %v, %v; Path = %q", changed, err, store.vals["Path"])
	}
}

func TestUserPathMissingValue(t *testing.T) {
	t.Parallel()
	store := newFakeValues()
	p, _, _ := newTestUserPath(t, store)
	if _, err := p.Append(testBin); err != nil || store.kinds["Path"] != RegExpandSZ {
		t.Fatalf("Append = %v; kind %d", err, store.kinds["Path"])
	}
	if _, err := p.Remove(testBin); err != nil {
		t.Fatal(err)
	}
	if _, ok := store.vals["Path"]; ok {
		t.Fatal("the value that Append made stays")
	}
}

func TestUserPathPlainKind(t *testing.T) {
	t.Parallel()
	store := newFakeValues()
	store.vals["Path"], store.kinds["Path"] = `C:\Other`, RegSZ
	p, _, _ := newTestUserPath(t, store)
	if _, err := p.Append(testBin); err != nil {
		t.Fatal(err)
	}
	// A REG_SZ value does not expand %USERPROFILE%.
	if store.vals["Path"] != `C:\Other;`+testBin || store.kinds["Path"] != RegSZ {
		t.Fatalf("Path = %q (%d)", store.vals["Path"], store.kinds["Path"])
	}
}

func TestUserPathRemove(t *testing.T) {
	t.Parallel()
	store := newFakeValues()
	store.vals["Path"], store.kinds["Path"] = `C:\USERS\U\.agent-toolbed\BIN\;C:\Other;%USERPROFILE%\.agent-toolbed\bin`, RegExpandSZ
	p, _, _ := newTestUserPath(t, store)
	if last, _ := p.Last(testBin); !last {
		t.Fatal("Last is false")
	}
	if changed, err := p.Remove(testBin); err != nil || !changed || store.vals["Path"] != `C:\Other` {
		t.Fatalf("Remove = %v, %v; Path = %q", changed, err, store.vals["Path"])
	}
	if changed, _ := p.Remove(testBin); changed {
		t.Fatal("a second Remove changes the value")
	}
}

func TestUserPathLongValue(t *testing.T) {
	t.Parallel()
	store := newFakeValues()
	var parts []string
	for i := 0; len(strings.Join(parts, ";")) < 3000; i++ {
		parts = append(parts, `C:\Tools\folder-number-`+strings.Repeat("x", i%20))
	}
	old := strings.Join(parts, ";")
	store.vals["Path"], store.kinds["Path"] = old, RegExpandSZ
	p, _, _ := newTestUserPath(t, store)
	if _, err := p.Append(testBin); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(store.vals["Path"], old+";") {
		t.Fatal("the long value was cut")
	}
	if _, err := p.Remove(testBin); err != nil || store.vals["Path"] != old {
		t.Fatalf("Remove: %v", err)
	}
}

func TestUserPathTarget(t *testing.T) {
	t.Parallel()
	store := newFakeValues()
	store.vals["Path"], store.kinds["Path"] = `C:\Other`, RegExpandSZ
	p, _, _ := newTestUserPath(t, store)
	dry := NewUserPathTarget(p, testBin, true)
	if st, err := dry.Add(t.Context()); err != nil || !st.Changed || store.writes != 0 {
		t.Fatalf("dry Add = %+v, %v; %d writes", st, err, store.writes)
	}
	tg := NewUserPathTarget(p, testBin, false)
	if st, _ := tg.Status(t.Context()); st.State != StateMissing || st.File != UserPathFile {
		t.Fatalf("Status = %+v", st)
	}
	if st, err := tg.Add(t.Context()); err != nil || !st.Changed {
		t.Fatalf("Add = %+v, %v", st, err)
	}
	store.vals["Path"] += `;C:\Later`
	if st, _ := tg.Status(t.Context()); st.State != StateOutdated {
		t.Fatalf("Status with a later entry = %+v", st)
	}
	if st, err := tg.Remove(t.Context()); err != nil || !st.Changed || store.vals["Path"] != `C:\Other;C:\Later` {
		t.Fatalf("Remove = %+v, %v; %q", st, err, store.vals["Path"])
	}
}

func newFakeValues() *fakeValues {
	return &fakeValues{vals: map[string]string{}, kinds: map[string]uint32{}}
}

func newTestUserPath(t *testing.T, store *fakeValues) (*UserPath, string, *int) {
	t.Helper()
	backups := t.TempDir()
	env := map[string]string{"USERPROFILE": `C:\Users\u`, "LOCALAPPDATA": `C:\Users\u\AppData\Local`}
	calls := 0
	at := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	p := NewUserPath(store, func(k string) string { return env[k] }, func() error { calls++; return nil }, backups, func() time.Time { return at })
	return p, backups, &calls
}
