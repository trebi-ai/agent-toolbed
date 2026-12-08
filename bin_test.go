package toolbed

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestReconcile(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	m.fakeMise(fakeMiseLock)
	m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ntools:\n  jq:\n  sling:\n  imagemagick:\n")
	m.write(filepath.Join(m.home, "toolbed.lock"), fakeLock)
	bin := filepath.Join(m.home, "bin")
	old := NewBin(bin, nil)
	if err := old.Stub("oldtool", "oldtool"); err != nil {
		t.Fatal(err)
	}
	if err := old.Link("rg", filepath.Join(m.prefix, "bin", "rg")); err != nil {
		t.Fatal(err)
	}
	m.write(filepath.Join(bin, "mine"), "#!/bin/sh\necho mine\n")
	m.symlink("/elsewhere/tool", filepath.Join(bin, "elsewhere"))

	rep, err := m.open(Options{Self: []string{"/x/agent-toolbed", "--home", m.home}}).Reconcile(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		command string
		target  string
		stub    string
	}{
		{"jq", filepath.Join(m.prefix, "bin", "jq"), ""},
		{"magick", filepath.Join(m.prefix, "bin", "magick"), ""},
		{"sling", "", "sling"},
		{"agent-toolbed", "/x/agent-toolbed", ""},
		{"elsewhere", "/elsewhere/tool", ""},
		{"mine", "", ""},
	}
	entries, err := NewBin(bin, nil).Entries()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]BinEntry{}
	for _, e := range entries {
		got[e.Command] = e
	}
	for _, tt := range tests {
		e, ok := got[tt.command]
		if !ok || e.Target != tt.target || e.Stub != (tt.stub != "") || e.Tool != tt.stub {
			t.Errorf("%s: entry %+v, present %v", tt.command, e, ok)
		}
	}
	for _, gone := range []string{"oldtool", "rg"} {
		if _, ok := got[gone]; ok {
			t.Errorf("%s stays", gone)
		}
	}
	if !slices.Equal(rep.Removed, []string{"oldtool", "rg"}) || !slices.Equal(rep.Stubbed, []string{"sling"}) ||
		!slices.Equal(rep.Linked, []string{"agent-toolbed", "convert", "jq", "magick"}) {
		t.Fatalf("report = %+v", rep)
	}
	again, err := m.open(Options{Self: []string{"/x/agent-toolbed"}}).Reconcile(t.Context())
	if err != nil || len(again.Linked)+len(again.Stubbed)+len(again.Removed) != 0 {
		t.Fatalf("second run = %+v, %v", again, err)
	}
}

func TestReconcileKeepsProductLink(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	m.symlink("/opt/product/bin/product", filepath.Join(m.home, "bin", SelfCommand))
	if _, err := m.open(Options{Self: []string{"/opt/product/bin/product", "toolbed"}}).Reconcile(t.Context()); err != nil {
		t.Fatal(err)
	}
	if target, err := os.Readlink(filepath.Join(m.home, "bin", SelfCommand)); err != nil || target != "/opt/product/bin/product" {
		t.Fatalf("link = %q, %v", target, err)
	}
}
