package fileedit

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestEditorLink(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	backups := filepath.Join(home, ".toolbed", "backups")
	at := time.Date(2026, 12, 7, 10, 14, 5, 0, time.UTC)
	ed := NewEditor(backups, home, func() time.Time { return at })
	target := filepath.Join(home, "store", "AGENTS.md")
	editorWrite(t, target, "# Rules\n", 0o600)
	path := filepath.Join(home, ".claude", "CLAUDE.md")
	res, err := ed.Link(path, target)
	if errors.Is(err, ErrNoLink) {
		t.Skipf("no links on this file system: %v", err)
	}
	if err != nil || !res.Changed || !res.Created || res.Backup != "" || res.Path != path {
		t.Fatalf("Link of a missing file = %+v, %v", res, err)
	}
	if got := editorRead(t, path); got != "# Rules\n" {
		t.Fatalf("the link reads %q", got)
	}

	// A plain file gets a backup and becomes a link.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	editorWrite(t, path, "# Mine\n", 0o600)
	res, err = ed.Link(path, target)
	backup := filepath.Join(backups, "2026-12-07T10-14-05", ".claude", "CLAUDE.md")
	if err != nil || !res.Changed || res.Created || res.Backup != backup {
		t.Fatalf("Link over a file = %+v, %v; want backup %s", res, err, backup)
	}
	if got := editorRead(t, backup); got != "# Mine\n" {
		t.Fatalf("backup = %q", got)
	}
	if got := editorRead(t, path); got != "# Rules\n" {
		t.Fatalf("the link reads %q", got)
	}

	// A missing target is an error, and the file stays.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	editorWrite(t, path, "# Dry\n", 0o600)
	if _, err = ed.Link(path, filepath.Join(home, "none")); err == nil {
		t.Fatal("Link to a missing target gives no error")
	}
	if got := editorRead(t, path); got != "# Dry\n" {
		t.Fatalf("the file changed: %q", got)
	}

	// A dry editor writes nothing.
	res, err = ed.DryRun().Link(path, target)
	if err != nil || !res.Changed || res.Backup != "" {
		t.Fatalf("dry Link = %+v, %v", res, err)
	}
	if st, err := os.Lstat(path); err != nil || st.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("a dry run changed the file: %v, %v", st, err)
	}
	if got := editorRead(t, path); got != "# Dry\n" {
		t.Fatalf("a dry run changed the text: %q", got)
	}
	if des, err := os.ReadDir(filepath.Join(backups, "2026-12-07T10-14-05", ".claude")); err != nil || len(des) != 1 {
		t.Fatalf("a dry run wrote a backup: %v, %v", des, err)
	}
}

func TestEditorPut(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	backups := filepath.Join(home, ".toolbed", "backups")
	at := time.Date(2026, 12, 7, 10, 14, 5, 0, time.UTC)
	ed := NewEditor(backups, home, func() time.Time { return at })
	target := filepath.Join(home, "store", "AGENTS.md")
	editorWrite(t, target, "# Rules\n", 0o600)
	path := filepath.Join(home, ".claude", "CLAUDE.md")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlink: %v", err)
		}
		t.Fatal(err)
	}

	// A link path becomes a plain file, and the old target keeps its bytes.
	res, err := ed.Put(path, []byte("# New\n"))
	backup := filepath.Join(backups, "2026-12-07T10-14-05", ".claude", "CLAUDE.md")
	if err != nil || !res.Changed || res.Created || res.Backup != backup {
		t.Fatalf("Put over a link = %+v, %v; want backup %s", res, err, backup)
	}
	if st, err := os.Lstat(path); err != nil || st.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("the path is still a link: %v, %v", st, err)
	}
	if got := editorRead(t, path); got != "# New\n" {
		t.Fatalf("the plain file = %q", got)
	}
	if got := editorRead(t, target); got != "# Rules\n" {
		t.Fatalf("the old target changed: %q", got)
	}
	if got := editorRead(t, backup); got != "# Rules\n" {
		t.Fatalf("backup = %q", got)
	}
	if st, err := os.Stat(path); runtime.GOOS != "windows" && (err != nil || st.Mode().Perm() != 0o600) {
		t.Fatalf("mode of a new plain file = %v, %v", st, err)
	}

	// A plain file with the same bytes gives no change.
	if res, err = ed.Put(path, []byte("# New\n")); err != nil || res.Changed || res.Backup != "" {
		t.Fatalf("Put of the same bytes = %+v, %v", res, err)
	}

	// A plain file keeps its mode.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	editorWrite(t, path, "# Mine\n", 0o640)
	if _, err = ed.Put(path, []byte("# Other\n")); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(path); runtime.GOOS != "windows" && (err != nil || st.Mode().Perm() != 0o640) {
		t.Fatalf("the plain file lost its mode: %v, %v", st, err)
	}

	// A dry editor writes nothing.
	res, err = ed.DryRun().Put(path, []byte("# Dry\n"))
	if err != nil || !res.Changed || res.Backup != "" {
		t.Fatalf("dry Put = %+v, %v", res, err)
	}
	if got := editorRead(t, path); got != "# Other\n" {
		t.Fatalf("a dry run changed the text: %q", got)
	}
	missing := filepath.Join(home, ".codex", "AGENTS.md")
	if res, err = ed.DryRun().Put(missing, []byte("# Dry\n")); err != nil || !res.Changed || !res.Created {
		t.Fatalf("dry Put of a missing file = %+v, %v", res, err)
	}
	if _, err := os.Lstat(missing); !os.IsNotExist(err) {
		t.Fatalf("a dry run made a file: %v", err)
	}
}

func editorWrite(t *testing.T, path, text string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
}

func editorRead(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
