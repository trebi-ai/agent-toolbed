package statepack

import (
	"archive/tar"
	"cmp"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

// Archive is an open state archive. OpenArchive reads the manifest and the
// lock; Unpack reads the files after them.
type Archive struct {
	tr       *tar.Reader
	manifest Manifest
	lock     []byte
}

// Target is one state folder that an unpack writes. Overwrites is the count
// of files of the archive that exist here with another size or mtime: 0 for
// a folder that does not exist, -1 when only a read of the archive tells.
type Target struct {
	Tool       string `json:"tool"`
	Path       string `json:"path"`
	Abs        string `json:"abs"`
	Exists     bool   `json:"exists"`
	Bytes      int64  `json:"bytes"`
	Overwrites int    `json:"overwrites"`
	dir        string
}

// UnpackPlan is what an unpack writes. Backup is the folder that gets a
// copy of each file before an overwrite. OverwriteNewer also overwrites a
// file of this machine that is newer than the file of the archive.
type UnpackPlan struct {
	Targets        []Target  `json:"targets"`
	Logins         []Login   `json:"logins,omitempty"`
	Backup         string    `json:"backup"`
	Warnings       []Warning `json:"warnings,omitempty"`
	OverwriteNewer bool      `json:"overwrite_newer,omitempty"`
}

// UnpackResult counts what an unpack wrote. Backed is the count of files
// copied to the backup before an overwrite. Newer is the count of files of
// this machine that are newer than the archive and stay.
type UnpackResult struct {
	Written  int       `json:"written"`
	Backed   int       `json:"backed"`
	Newer    int       `json:"newer,omitempty"`
	Skipped  []Skip    `json:"skipped,omitempty"`
	Warnings []Warning `json:"warnings,omitempty"`
}

// Skip is a tool of the archive that the unpack leaves out.
type Skip struct {
	Tool   string `json:"tool"`
	Reason string `json:"reason"`
}

// Unpacker writes the folders of an archive below one home.
type Unpacker struct {
	home    string
	backups string
	now     func() time.Time
	log     *slog.Logger
	goos    string
}

// backupStamp is the format of the folder of one backup time.
const backupStamp = "2006-01-02T15-04-05"

// maxMeta is the largest manifest or lock that OpenArchive reads.
const maxMeta = 16 << 20

// tmpSuffix ends the name of a file that an unpack writes before the rename.
const tmpSuffix = ".agent-toolbed-tmp"

// OpenArchive reads a gzip stream up to the end of the lock. It reads no
// file of the folders yet, so r can be a pipe.
func OpenArchive(r io.Reader) (*Archive, error) {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return nil, fmt.Errorf("open state archive: %w: %w", ErrFormat, err)
	}
	a := &Archive{tr: tar.NewReader(gz)}
	m, err := a.meta(manifestName)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(m, &a.manifest); err != nil {
		return nil, fmt.Errorf("open state archive: %w: manifest: %w", ErrFormat, err)
	}
	if a.manifest.Format != Format {
		return nil, fmt.Errorf("open state archive: %w: format %d; this build reads format %d", ErrFormat, a.manifest.Format, Format)
	}
	for _, it := range a.manifest.Items {
		if it.Dir == "" || it.Dir == "." || it.Dir == ".." || strings.ContainsAny(it.Dir, `/\`) {
			return nil, fmt.Errorf("open state archive: %w: folder %q of %s", ErrUnsafePath, it.Dir, it.Tool)
		}
	}
	if a.lock, err = a.meta(lockName); err != nil {
		return nil, err
	}
	return a, nil
}

// NewUnpacker makes an unpacker for the state folders below home. A
// backup goes to <backupsDir>/<time>/state/. log nil is slog.Default().
func NewUnpacker(home, backupsDir string, log *slog.Logger) *Unpacker {
	return &Unpacker{home: home, backups: backupsDir, now: time.Now, log: cmp.Or(log, slog.Default()), goos: runtime.GOOS}
}

func (a *Archive) Manifest() Manifest { return a.manifest }

// Lock gives the lock file text of the archive.
func (a *Archive) Lock() []byte { return a.lock }

// meta reads the next entry, which must be name.
func (a *Archive) meta(name string) ([]byte, error) {
	h, err := a.tr.Next()
	if err != nil {
		return nil, fmt.Errorf("open state archive: %w: %w", ErrFormat, err)
	}
	if h.Name != name || h.Typeflag != tar.TypeReg || h.Size > maxMeta {
		return nil, fmt.Errorf("open state archive: %w: entry %q where %s must be", ErrFormat, h.Name, name)
	}
	data, err := io.ReadAll(a.tr)
	if err != nil {
		return nil, fmt.Errorf("open state archive: %s: %w", name, err)
	}
	return data, nil
}

// Plan maps each folder of the archive to the same ~/… path below this
// home. tools empty selects all. A pack from another system gives a
// warning for each folder, because the tool can read another path there.
func (u *Unpacker) Plan(ctx context.Context, a *Archive, tools []string) (*UnpackPlan, error) {
	m := a.manifest
	for _, t := range tools {
		if !slices.ContainsFunc(m.Items, func(it ManifestItem) bool { return it.Tool == t }) {
			return nil, fmt.Errorf("%w: %s is not in the archive", ErrNoState, t)
		}
	}
	plan := &UnpackPlan{Backup: filepath.Join(u.backups, u.now().Format(backupStamp), "state")}
	from, _, _ := strings.Cut(m.Platform, "-")
	for _, it := range m.Items {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(tools) > 0 && !slices.Contains(tools, it.Tool) {
			continue
		}
		if !strings.HasPrefix(it.Path, "~/") {
			return nil, fmt.Errorf("state of %s: %w: %s", it.Tool, ErrOutsideHome, it.Path)
		}
		abs, tilde, err := homePath(u.home, it.Path)
		if err != nil {
			return nil, fmt.Errorf("state of %s: %w", it.Tool, err)
		}
		t := Target{Tool: it.Tool, Path: tilde, Abs: abs, Bytes: it.Bytes, dir: it.Dir}
		if _, err := os.Lstat(abs); err == nil {
			t.Exists, t.Overwrites = true, -1
		}
		plan.Targets = append(plan.Targets, t)
		if from != "" && from != u.goos {
			plan.Warnings = append(plan.Warnings, Warning{Code: WarnNoPathHere, Path: tilde,
				Text: fmt.Sprintf("packed on %s: check that %s reads %s on %s", from, it.Tool, tilde, u.goos)})
		}
	}
	for _, l := range m.Logins {
		if len(tools) == 0 || slices.Contains(tools, l.Tool) {
			plan.Logins = append(plan.Logins, l)
		}
	}
	return plan, nil
}

// Unpack writes the folders, files and links of the archive. A file that
// exists goes to the backup first. Files of a target folder that are not
// in the archive stay. An unsafe entry stops the unpack before it writes
// that entry; the result counts the entries before it.
func (u *Unpacker) Unpack(ctx context.Context, a *Archive, plan *UnpackPlan) (*UnpackResult, error) {
	return u.apply(ctx, a, plan, true)
}

// Check reads the archive like Unpack and writes nothing. It sets the
// Overwrites of each target, and the result counts what Unpack would write.
func (u *Unpacker) Check(ctx context.Context, a *Archive, plan *UnpackPlan) (*UnpackResult, error) {
	return u.apply(ctx, a, plan, false)
}

func (u *Unpacker) apply(ctx context.Context, a *Archive, plan *UnpackPlan, write bool) (*UnpackResult, error) {
	res := &UnpackResult{}
	targets := map[string]*Target{}
	for i := range plan.Targets {
		plan.Targets[i].Overwrites = 0
		targets[plan.Targets[i].dir] = &plan.Targets[i]
	}
	inArchive := map[string]bool{}
	for _, it := range a.manifest.Items {
		inArchive[it.Dir] = true
		if targets[it.Dir] == nil {
			res.Skipped = append(res.Skipped, Skip{Tool: it.Tool, Reason: "not selected"})
		}
	}
	for {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		h, err := a.tr.Next()
		if errors.Is(err, io.EOF) {
			return res, nil
		}
		if err != nil {
			return res, fmt.Errorf("unpack: %w", err)
		}
		dir, rel, err := entryPath(h.Name)
		if err != nil {
			return res, err
		}
		t := targets[dir]
		if t == nil {
			if inArchive[dir] {
				continue
			}
			return res, fmt.Errorf("unpack: %w: %s is not in the manifest", ErrUnsafePath, h.Name)
		}
		f := unpackFile{u: u, t: t, rel: rel, h: h, src: a.tr, plan: plan, res: res, write: write}
		if err := f.apply(); err != nil {
			return res, err
		}
	}
}

// unpackFile is one entry of an archive and the target that gets it.
type unpackFile struct {
	u     *Unpacker
	t     *Target
	rel   string
	h     *tar.Header
	src   io.Reader
	plan  *UnpackPlan
	res   *UnpackResult
	write bool
}

func (f *unpackFile) apply() error {
	dest := filepath.Join(f.t.Abs, filepath.FromSlash(f.rel))
	shown := path.Join(f.t.Path, f.rel)
	if f.rel == "" && f.h.Typeflag != tar.TypeDir {
		return fmt.Errorf("unpack: %w: %s is not a folder", ErrUnsafePath, f.h.Name)
	}
	if f.rel != "" {
		ok, err := inside(f.t.Abs, filepath.Dir(dest))
		if err != nil {
			return fmt.Errorf("unpack %s: %w", shown, err)
		}
		if !ok {
			return fmt.Errorf("unpack: %w: %s goes through a link out of %s", ErrUnsafePath, shown, f.t.Path)
		}
	}
	var err error
	switch f.h.Typeflag {
	case tar.TypeDir:
		err = f.folder(dest)
	case tar.TypeReg:
		err = f.file(dest, shown)
	case tar.TypeSymlink:
		if !linkInside(f.rel, f.h.Linkname) {
			return fmt.Errorf("unpack: %w: %s links to %s, out of %s", ErrUnsafePath, shown, f.h.Linkname, f.t.Path)
		}
		err = f.link(dest)
	default:
		return fmt.Errorf("unpack: %w: %s has entry type %q", ErrUnsafePath, shown, f.h.Typeflag)
	}
	if err != nil {
		return fmt.Errorf("unpack %s: %w", shown, err)
	}
	return nil
}

// folder makes a folder with mode 0700 when the source had 0700, else 0755.
func (f *unpackFile) folder(dest string) error {
	if _, err := os.Lstat(dest); err == nil {
		// A link to a folder is fine: the check of each entry below it
		// keeps the writes in the target.
		if fi, err := os.Stat(dest); err != nil || !fi.IsDir() {
			return errors.New("not a folder on this machine")
		}
		return nil
	}
	if !f.write {
		return nil
	}
	mode := fs.FileMode(0o755)
	if f.h.Mode&0o777 == 0o700 {
		mode = 0o700
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return err
	}
	return os.Mkdir(dest, mode)
}

// file writes a regular file through a temporary file and a rename. A file
// with the same size and mtime stays. A newer file of this machine stays,
// unless the plan says OverwriteNewer.
func (f *unpackFile) file(dest, shown string) error {
	mtime := f.h.ModTime.Truncate(time.Second)
	fi, err := os.Lstat(dest)
	exists := err == nil
	if exists {
		here := fi.ModTime().Truncate(time.Second)
		switch {
		case fi.IsDir():
			return errors.New("a folder on this machine")
		case fi.Mode().IsRegular() && fi.Size() == f.h.Size && here.Equal(mtime):
			return nil
		case fi.Mode().IsRegular() && here.After(mtime) && !f.plan.OverwriteNewer:
			f.res.Newer++
			f.res.Warnings = append(f.res.Warnings, Warning{Code: WarnNewerHere, Path: shown,
				Text: shown + " is newer on this machine; it stays"})
			return nil
		}
	}
	return f.replace(dest, exists, func(tmp string) error {
		w, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		if _, err := io.CopyN(w, f.src, f.h.Size); err != nil {
			_ = w.Close() // the copy error wins
			return err
		}
		if err := w.Close(); err != nil {
			return err
		}
		if err := os.Chmod(tmp, fs.FileMode(f.h.Mode)&fs.ModePerm); err != nil {
			return err
		}
		return os.Chtimes(tmp, mtime, mtime)
	})
}

// link makes a symlink. A link with the same target stays.
func (f *unpackFile) link(dest string) error {
	target := filepath.FromSlash(f.h.Linkname)
	fi, err := os.Lstat(dest)
	exists := err == nil
	if exists {
		if fi.IsDir() {
			return errors.New("a folder on this machine")
		}
		if cur, err := os.Readlink(dest); err == nil && cur == target {
			return nil
		}
	}
	return f.replace(dest, exists, func(tmp string) error { return os.Symlink(target, tmp) })
}

// replace counts a write, copies an old file to the backup, makes the new
// file at a temporary name with create, and renames it to dest.
func (f *unpackFile) replace(dest string, exists bool, create func(tmp string) error) error {
	f.res.Written++
	if exists {
		f.t.Overwrites++
		f.res.Backed++
	}
	if !f.write {
		return nil
	}
	if exists {
		if err := backup(dest, filepath.Join(f.plan.Backup, f.t.dir, filepath.FromSlash(f.rel))); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return err
	}
	tmp := dest + tmpSuffix
	if err := os.Remove(tmp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := create(tmp); err != nil {
		_ = os.Remove(tmp) // the create error wins
		return err
	}
	if err := os.Rename(tmp, dest); err != nil {
		_ = os.Remove(tmp) // the rename error wins
		return err
	}
	return nil
}

// entryPath checks the name of a file entry and splits it into the folder
// of the item and the slash path in it.
func entryPath(name string) (dir, rel string, err error) {
	clean := strings.TrimSuffix(name, "/")
	bad := clean == "" || strings.Contains(clean, `\`) || path.IsAbs(clean) || filepath.IsAbs(clean) ||
		filepath.VolumeName(clean) != "" || path.Clean(clean) != clean ||
		slices.Contains(strings.Split(clean, "/"), "..")
	rest, ok := strings.CutPrefix(clean, filesPrefix)
	if bad || !ok || rest == "" {
		return "", "", fmt.Errorf("unpack: %w: %q", ErrUnsafePath, name)
	}
	dir, rel, _ = strings.Cut(rest, "/")
	return dir, rel, nil
}

// inside tells if dir, or its nearest parent that exists, stays in root
// after each link resolves.
func inside(root, dir string) (bool, error) {
	realRoot, err := filepath.EvalSymlinks(root)
	if errors.Is(err, fs.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	for {
		if _, err := os.Lstat(dir); err == nil {
			break
		}
		up := filepath.Dir(dir)
		if dir == root || up == dir {
			return true, nil
		}
		dir = up
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return false, err
	}
	rel, err := filepath.Rel(realRoot, real)
	if err != nil {
		return false, nil // a path on another volume is outside
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)), nil
}

// backup copies a file or a link to dst with mode 0600, in folders with
// mode 0700.
func backup(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return fmt.Errorf("backup: %w", err)
	}
	fi, err := os.Lstat(src)
	if err != nil {
		return fmt.Errorf("backup: %w", err)
	}
	if fi.Mode()&fs.ModeSymlink != 0 {
		target, err := os.Readlink(src)
		if err != nil {
			return fmt.Errorf("backup: %w", err)
		}
		if err := os.Symlink(target, dst); err != nil {
			return fmt.Errorf("backup: %w", err)
		}
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("backup: %w", err)
	}
	defer func() { _ = in.Close() }() // a read-only file
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("backup: %w", err)
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close() // the copy error wins
		return fmt.Errorf("backup: %w", err)
	}
	if err := out.Close(); err != nil {
		return fmt.Errorf("backup: %w", err)
	}
	return nil
}
