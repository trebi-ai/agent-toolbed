package toolbed

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestView(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ntools:\n  jq:\n  rg:\n  sling:\n  imagemagick:\n")
	b := m.open(Options{Self: []string{"/x/toolbed"}})
	dir, err := b.View(t.Context(), []string{"sling", "jq", "jq"})
	if err != nil {
		t.Fatal(err)
	}
	again, err := b.View(t.Context(), []string{"jq", "sling"})
	if err != nil || again != dir || filepath.Dir(dir) != b.Home().Views() || len(filepath.Base(dir)) != 12 {
		t.Fatalf("View = %s, %v; first %s", again, err, dir)
	}
	entries, err := NewBin(dir, nil).Entries()
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Command)
	}
	if !slices.Equal(names, []string{"jq", "sling"}) {
		t.Fatalf("view holds %v", names)
	}
	if entries[0].Target != filepath.Join(m.prefix, "bin", "jq") || !entries[1].Stub {
		t.Fatalf("entries = %+v", entries)
	}
	other, err := b.View(t.Context(), []string{"rg"})
	if err != nil || other == dir {
		t.Fatalf("a second set of names gives %s, %v", other, err)
	}

	old := time.Now().Add(-8 * 24 * time.Hour)
	if err := os.Chtimes(dir, old, old); err != nil {
		t.Fatal(err)
	}
	rep, err := b.Doctor(t.Context(), DoctorOptions{})
	if err != nil || !slices.ContainsFunc(rep.Findings, func(f Finding) bool { return f.Area == "views" && f.Fixable }) {
		t.Fatalf("doctor has no views note: %+v %v", rep.Findings, err)
	}
	gone, err := b.PruneViews(ViewMaxAge, time.Now())
	if err != nil || !slices.Equal(gone, []string{dir}) {
		t.Fatalf("PruneViews = %v, %v", gone, err)
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatal("PruneViews removed a new view")
	}
}

func TestUninstall(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ntools:\n  jq:\n")
	b := m.open(Options{Self: []string{"/x/toolbed"}})
	if _, err := b.Reconcile(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := b.View(t.Context(), []string{"jq"}); err != nil {
		t.Fatal(err)
	}
	m.write(filepath.Join(m.home, "bin", "mine"), "#!/bin/sh\n")
	rep, err := b.Uninstall(t.Context(), UninstallOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(rep.Removed, []string{b.Home().Views()}) || !slices.Contains(rep.Kept, filepath.Join(m.home, "bin", "mine")) {
		t.Fatalf("Uninstall = %+v", rep)
	}
	if des, _ := os.ReadDir(b.Home().Bin()); len(des) != 1 {
		t.Fatalf("bin holds %d entries; want only the file of the user", len(des))
	}
	if m.out("uninstalled") != "" {
		t.Fatal("a manager got an uninstall")
	}
	m.write(filepath.Join(m.home, "backups", "x", ".bashrc"), "a=1\n")
	if _, err := m.open(Options{Self: []string{"/x/toolbed"}, Asker: yesAsker{}}).Uninstall(t.Context(), UninstallOptions{Purge: true}); err != nil {
		t.Fatal(err)
	}
	des, _ := os.ReadDir(m.home)
	if len(des) != 1 || des[0].Name() != "backups" {
		t.Fatalf("home after purge = %v", des)
	}
	ro := m.open(Options{ReadOnly: true})
	if _, err := ro.Uninstall(t.Context(), UninstallOptions{}); err == nil {
		t.Fatal("read-only Uninstall works")
	}
}
