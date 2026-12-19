// Package fileedit edits the files of the user: it keeps backups before
// each change, and writes a named marked block without touching other
// blocks.
package fileedit

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Editor changes a file of the user, a shell file or a harness config. It
// copies the old file to the backups folder before each change.
type Editor struct {
	backups  string
	userHome string
	now      func() time.Time
	dry      bool
}

// ErrNoLink means that the file system refuses a file link.
var ErrNoLink = errors.New("fileedit: links are not available on this file system")

// Edit is the result of one Edit call. Backup is the copy of the old file,
// empty when there was no file or no change.
type Edit struct {
	Path    string `json:"path"`
	Changed bool   `json:"changed"`
	Created bool   `json:"created,omitempty"`
	Backup  string `json:"backup,omitempty"`
}

// BackupStamp is the format of the folder of one backup time.
const BackupStamp = "2006-01-02T15-04-05"

// NewEditor makes an editor that writes backups under backupsDir. A backup
// keeps the path of the file relative to userHome. now nil is time.Now.
func NewEditor(backupsDir, userHome string, now func() time.Time) *Editor {
	if now == nil {
		now = time.Now
	}
	return &Editor{backups: backupsDir, userHome: userHome, now: now}
}

// DryRun gives a copy of the editor that writes nothing. Its Edit still
// tells what would change.
func (e *Editor) DryRun() *Editor {
	c := *e
	c.dry = true
	return &c
}

// Edit reads the file at path, through a symlink to the real file, and
// calls change. When the bytes change, it copies the old file to
// <backups>/<time>/<path relative to the user home> with mode 0600, then
// writes the new bytes through a temporary file and a rename, with the old
// mode. A missing file is empty content.
func (e *Editor) Edit(path string, change func([]byte) ([]byte, bool, error)) (Edit, error) {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	res := Edit{Path: path}
	old, err := os.ReadFile(path)
	missing := errors.Is(err, fs.ErrNotExist)
	if err != nil && !missing {
		return res, fmt.Errorf("read %s: %w", path, err)
	}
	out, changed, err := change(old)
	if err != nil {
		return res, fmt.Errorf("edit %s: %w", path, err)
	}
	if !changed || bytes.Equal(out, old) {
		return res, nil
	}
	res.Changed, res.Created = true, missing
	if e.dry {
		return res, nil
	}
	mode := fs.FileMode(0o600)
	if !missing {
		if st, err := os.Stat(path); err == nil {
			mode = st.Mode().Perm()
		}
		if res.Backup, err = e.backup(path, old); err != nil {
			return res, err
		}
	}
	return res, write(path, out, mode)
}

// Link makes a link at path that points to target. When path holds a file
// or a link, it copies the old bytes, read through a link, to the backups
// folder first. It makes the link at a temporary name and renames it over
// path. A dry editor writes nothing and gives the Edit.
func (e *Editor) Link(path, target string) (Edit, error) {
	res := Edit{Path: path}
	if _, err := os.Stat(target); err != nil {
		return res, fmt.Errorf("link %s: target %s: %w", path, target, err)
	}
	old, err := os.ReadFile(path)
	missing := errors.Is(err, fs.ErrNotExist)
	if err != nil && !missing {
		return res, fmt.Errorf("read %s: %w", path, err)
	}
	res.Changed, res.Created = true, missing
	if e.dry {
		return res, nil
	}
	tmp, err := symlink(path, target)
	if err != nil {
		return res, err
	}
	if !missing {
		if res.Backup, err = e.backup(path, old); err != nil {
			_ = os.Remove(tmp) // the link is not placed
			return res, err
		}
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp) // the rename error wins
		return res, fmt.Errorf("link %s: %w", path, err)
	}
	return res, nil
}

// Put writes data to path as a plain file. It does not follow a link at
// path: the link or the file is replaced. Like Edit, it copies the old
// bytes to the backups folder first and writes through a temporary file and
// a rename. The mode is 0600, or the old mode of a plain file. A plain file
// with the same bytes gives no change.
func (e *Editor) Put(path string, data []byte) (Edit, error) {
	res := Edit{Path: path}
	old, err := os.ReadFile(path)
	missing := errors.Is(err, fs.ErrNotExist)
	if err != nil && !missing {
		return res, fmt.Errorf("read %s: %w", path, err)
	}
	mode := fs.FileMode(0o600)
	if !missing {
		link := true
		if st, serr := os.Lstat(path); serr == nil && st.Mode()&os.ModeSymlink == 0 {
			link, mode = false, st.Mode().Perm()
		}
		if !link && bytes.Equal(old, data) {
			return res, nil
		}
	}
	res.Changed, res.Created = true, missing
	if e.dry {
		return res, nil
	}
	if !missing {
		if res.Backup, err = e.backup(path, old); err != nil {
			return res, err
		}
	}
	return res, write(path, data, mode)
}

// backup writes old to a new file under the backups folder.
func (e *Editor) backup(path string, old []byte) (string, error) {
	rel := ""
	homes := []string{e.userHome}
	if real, err := filepath.EvalSymlinks(e.userHome); err == nil {
		homes = append(homes, real)
	}
	for _, h := range homes {
		if r, err := filepath.Rel(h, path); h != "" && err == nil && !strings.HasPrefix(r, "..") {
			rel = r
			break
		}
	}
	if rel == "" {
		p := filepath.ToSlash(filepath.Clean(path))
		vol := filepath.VolumeName(path)
		if vol != "" {
			p = strings.TrimPrefix(p, filepath.ToSlash(vol))
			rel = filepath.Join("root", strings.Trim(filepath.ToSlash(vol), `/\:`), strings.TrimLeft(p, "/:"))
		} else {
			rel = filepath.Join("root", strings.TrimLeft(p, "/:"))
		}
	}
	base := filepath.Join(e.backups, e.now().Format(BackupStamp), rel)
	dst := base
	for i := 1; ; i++ {
		_, err := os.Lstat(dst)
		if errors.Is(err, fs.ErrNotExist) {
			break
		}
		if err != nil {
			return "", fmt.Errorf("backup %s: %w", dst, err)
		}
		dst = fmt.Sprintf("%s.%d", base, i)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return "", fmt.Errorf("backup %s: %w", path, err)
	}
	if err := os.WriteFile(dst, old, 0o600); err != nil {
		return "", fmt.Errorf("backup %s: %w", path, err)
	}
	return dst, nil
}

// write writes data through a temporary file in the same folder and a
// rename.
func write(path string, data []byte, mode fs.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("make %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".toolbed.*")
	if err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	defer os.Remove(tmp.Name()) //nolint:errcheck // gone after the rename
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Chmod(mode)
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

// symlink makes a link to target at a temporary name in the folder of path.
// It gives the temporary name.
func symlink(path, target string) (string, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("link %s: %w", path, err)
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".toolbed.*")
	if err == nil {
		// The link takes the name of the temporary file. Windows refuses to
		// remove a file that is open, so the file closes first.
		cerr := tmp.Close()
		if err = os.Remove(tmp.Name()); cerr != nil && err == nil {
			err = cerr
		}
	}
	if err == nil {
		if err = os.Symlink(target, tmp.Name()); noLink(err) {
			err = fmt.Errorf("%w: %w", ErrNoLink, err)
		}
	}
	if err != nil {
		return "", fmt.Errorf("link %s: %w", path, err)
	}
	return tmp.Name(), nil
}
