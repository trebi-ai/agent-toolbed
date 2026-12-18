//go:build windows

package harness

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestMakeLinkJunction(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "target")
	if err := os.MkdirAll(target, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "SKILL.md"), []byte("# t\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := makeLink(target, link); err != nil {
		if errors.Is(err, errNoLink) {
			t.Skipf("no links on this file system: %v", err)
		}
		t.Fatal(err)
	}
	got, ok := linkTarget(link)
	if !ok || !samePath(got, target) {
		t.Fatalf("linkTarget = %q, %v; want %q", got, ok, target)
	}
	if _, err := os.Stat(filepath.Join(link, "SKILL.md")); err != nil {
		t.Fatalf("the link does not reach the target: %v", err)
	}
}
