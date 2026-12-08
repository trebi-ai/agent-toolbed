//go:build unix

package statepack

import (
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
)

func TestPlanSpecialAndLinks(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	root := filepath.Join(home, ".tool")
	writeTree(t, root, map[string]string{"a/file": "x"})
	if err := syscall.Mkfifo(filepath.Join(root, "fifo"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, target := range map[string]string{"in": "a/file", "up": "../.tool/a", "etc": "/etc", "out": "../x"} {
		if err := os.Symlink(target, filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	plan, err := newTestPacker(t, home, nil, "linux").Plan(t.Context(), []Entry{{Tool: "tool", Path: "~/.tool"}})
	if err != nil {
		t.Fatal(err)
	}
	it := plan.Items[0]
	codes := map[string]WarningCode{}
	for _, w := range it.Warnings {
		codes[filepath.Base(w.Path)] = w.Code
	}
	want := map[string]WarningCode{"fifo": WarnSpecialFile, "etc": WarnLinkOutside, "up": WarnLinkOutside, "out": WarnLinkOutside}
	if len(codes) != len(want) {
		t.Fatalf("warnings = %+v", it.Warnings)
	}
	for k, v := range want {
		if codes[k] != v {
			t.Errorf("%s: %s, want %s", k, codes[k], v)
		}
	}
	if !slices.Contains(it.walk, "in") {
		t.Fatalf("walk = %q; the link inside must stay", it.walk)
	}
}
