//go:build !windows

package harness

import (
	"os"
	"path/filepath"
)

// makeLink makes a symbolic link at link that points to target.
func makeLink(target, link string) error { return os.Symlink(target, link) }

// linkTarget gives the target of a symbolic link.
func linkTarget(link string) (string, bool) {
	t, err := os.Readlink(link)
	if err != nil {
		return "", false
	}
	if !filepath.IsAbs(t) {
		t = filepath.Join(filepath.Dir(link), t)
	}
	return filepath.Clean(t), true
}
