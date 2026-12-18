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
	"strconv"
	"strings"
	"time"
)

// Packer plans and writes a pack of the state folders below one home.
type Packer struct {
	home  string
	hints *LoginHints
	now   func() time.Time
	log   *slog.Logger
	// open opens a file to pack. Tests replace it.
	open func(name string) (io.ReadCloser, error)
}

// PackMeta is the data of an archive that does not come from the folders.
// Lock is the lock file text with the entries of the selected tools. Needs
// are the names of the needs file, or the tool names. NeedsFile is the
// needs file as ~/…, or its base name.
type PackMeta struct {
	Needs          []string
	NeedsFile      string
	Lock           []byte
	ToolbedVersion string
	Platform       string
}

// NewPacker makes a packer for the state folders below home. hints nil
// names no login; log nil is slog.Default().
func NewPacker(home string, hints *LoginHints, log *slog.Logger) *Packer {
	return &Packer{home: home, hints: hints, now: time.Now, log: cmp.Or(log, slog.Default()),
		open: func(name string) (io.ReadCloser, error) { return os.Open(name) }}
}

// Plan walks each state folder with no symlink follow. It counts the files
// and the bytes to pack and the size of each skipped path, and names the
// logins that a folder copy does not move. A missing folder is a warning.
func (p *Packer) Plan(ctx context.Context, entries []Entry) (*Plan, error) {
	plan := &Plan{}
	dirs := map[string]int{}
	seen := map[string]bool{}
	for _, e := range entries {
		if !seen[e.Tool] {
			seen[e.Tool] = true
			if l, ok := p.hints.For(ctx, e.Tool); ok {
				plan.Logins = append(plan.Logins, l)
			}
		}
		if e.Path == "" {
			continue
		}
		abs, tilde, err := homePath(p.home, e.Path)
		if err != nil {
			return nil, fmt.Errorf("state of %s: %w", e.Tool, err)
		}
		dirs[e.Tool]++
		it := Item{Tool: e.Tool, Path: tilde, Abs: abs, dir: e.Tool, skip: e.Skip}
		if n := dirs[e.Tool]; n > 1 {
			it.dir = e.Tool + "#" + strconv.Itoa(n)
		}
		if err := p.walk(ctx, &it); err != nil {
			return nil, err
		}
		plan.Bytes += it.Bytes
		plan.Items = append(plan.Items, it)
	}
	if len(plan.Items) == 0 && len(plan.Logins) == 0 {
		return nil, fmt.Errorf("%w: no selected tool has a state entry", ErrNoState)
	}
	if plan.Bytes > LargeBytes {
		plan.Warnings = append(plan.Warnings, Warning{Code: WarnLarge,
			Text: fmt.Sprintf("the pack holds %d bytes before compression", plan.Bytes)})
	}
	return plan, nil
}

// Pack writes the gzip tar of a plan: manifest.json, lock.yaml, then each
// folder, file and link below files/<dir>/. It keeps the mode bits and the
// mtime, not the owner. A file that changes size while it is read keeps the
// size of its header.
func (p *Packer) Pack(ctx context.Context, plan *Plan, meta PackMeta, w io.Writer) error {
	gz := gzip.NewWriter(w)
	tw := tar.NewWriter(gz)
	m, err := json.MarshalIndent(p.Manifest(plan, meta), "", "  ")
	if err != nil {
		return fmt.Errorf("pack: manifest: %w", err)
	}
	now := p.now().UTC().Truncate(time.Second)
	for _, f := range []struct {
		name string
		data []byte
	}{{manifestName, append(m, '\n')}, {lockName, meta.Lock}} {
		h := &tar.Header{Typeflag: tar.TypeReg, Name: f.name, Mode: 0o600, Size: int64(len(f.data)), ModTime: now}
		if err := tw.WriteHeader(h); err != nil {
			return fmt.Errorf("pack: %s: %w", f.name, err)
		}
		if _, err := tw.Write(f.data); err != nil {
			return fmt.Errorf("pack: %s: %w", f.name, err)
		}
	}
	for i := range plan.Items {
		if err := p.packItem(ctx, tw, &plan.Items[i]); err != nil {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return fmt.Errorf("pack: %w", err)
	}
	if err := gz.Close(); err != nil {
		return fmt.Errorf("pack: %w", err)
	}
	return nil
}

// Manifest gives the manifest that Pack writes for a plan. A missing folder
// is not in it.
func (p *Packer) Manifest(plan *Plan, meta PackMeta) Manifest {
	m := Manifest{Format: Format, Created: p.now().UTC().Truncate(time.Second), Platform: meta.Platform,
		ToolbedVersion: meta.ToolbedVersion, NeedsFile: meta.NeedsFile, Needs: meta.Needs,
		Items: []ManifestItem{}, Logins: plan.Logins}
	for _, it := range plan.Items {
		if it.Exists {
			m.Items = append(m.Items, ManifestItem{Tool: it.Tool, Dir: it.dir, Path: it.Path, Files: it.Files,
				Bytes: it.Bytes, Skip: it.skip})
		}
	}
	return m
}

// walk fills the counts, the skipped paths and the warnings of one item.
func (p *Packer) walk(ctx context.Context, it *Item) error {
	for _, bad := range SkipList(it.skip).Invalid() {
		it.Warnings = append(it.Warnings, Warning{Code: WarnBadSkip, Path: bad,
			Text: fmt.Sprintf("skip %q of %s is not a valid pattern; it matches nothing", bad, it.Tool)})
	}
	st, err := os.Stat(it.Abs)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		it.Warnings = append(it.Warnings, Warning{Code: WarnPathMissing, Path: it.Path,
			Text: it.Path + " is not on this machine"})
		return nil
	case err != nil:
		return fmt.Errorf("state of %s: %w", it.Tool, err)
	case !st.IsDir():
		it.Warnings = append(it.Warnings, Warning{Code: WarnSpecialFile, Path: it.Path,
			Text: it.Path + " is not a folder; state takes a folder"})
		return nil
	}
	it.Exists = true
	root := it.Abs
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}
	return filepath.WalkDir(root, func(abs string, d fs.DirEntry, err error) error {
		if err != nil {
			return fmt.Errorf("state of %s: %w", it.Tool, err)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(root, abs)
		if err != nil {
			return fmt.Errorf("state of %s: %w", it.Tool, err)
		}
		if rel == "." {
			return nil
		}
		return p.visit(it, abs, filepath.ToSlash(rel), d)
	})
}

// visit adds one path of the walk to the item.
func (p *Packer) visit(it *Item, abs, rel string, d fs.DirEntry) error {
	shown := it.Path + "/" + rel
	if SkipList(it.skip).Match(rel) {
		n, err := treeSize(abs, d)
		if err != nil {
			return fmt.Errorf("state of %s: %w", it.Tool, err)
		}
		it.Skipped = append(it.Skipped, Skipped{Rel: rel, Bytes: n})
		if d.IsDir() {
			return filepath.SkipDir
		}
		return nil
	}
	mode := d.Type()
	switch {
	case mode.IsDir():
		it.walk = append(it.walk, rel)
	case mode.IsRegular():
		fi, err := d.Info()
		if err != nil {
			return fmt.Errorf("state of %s: %w", it.Tool, err)
		}
		it.Files++
		it.Bytes += fi.Size()
		it.walk = append(it.walk, rel)
	case mode&fs.ModeSymlink != 0:
		target, err := os.Readlink(abs)
		if err != nil {
			return fmt.Errorf("state of %s: %w", it.Tool, err)
		}
		if !linkInside(rel, target) {
			it.Warnings = append(it.Warnings, Warning{Code: WarnLinkOutside, Path: shown,
				Text: fmt.Sprintf("%s links to %s, outside the folder; not packed", shown, target)})
			return nil
		}
		it.walk = append(it.walk, rel)
	default:
		it.Warnings = append(it.Warnings, Warning{Code: WarnSpecialFile, Path: shown,
			Text: shown + " is a socket, a pipe or a device; not packed"})
	}
	return nil
}

// packItem writes the folders, files and links of one item.
func (p *Packer) packItem(ctx context.Context, tw *tar.Writer, it *Item) error {
	if !it.Exists {
		return nil
	}
	root := it.Abs
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}
	if err := p.packOne(tw, root, filesPrefix+it.dir); err != nil {
		return fmt.Errorf("pack %s: %s: %w", it.Tool, strings.TrimPrefix(it.Path, "~/"), err)
	}
	for _, rel := range it.walk {
		if err := ctx.Err(); err != nil {
			return err
		}
		shown := path.Join(strings.TrimPrefix(it.Path, "~/"), rel)
		if err := p.packOne(tw, filepath.Join(root, filepath.FromSlash(rel)), filesPrefix+it.dir+"/"+rel); err != nil {
			return fmt.Errorf("pack %s: %s: %w", it.Tool, shown, err)
		}
	}
	return nil
}

// packOne writes one folder, file or link. A path that is gone or changed
// its kind since the plan is left out.
func (p *Packer) packOne(tw *tar.Writer, abs, name string) error {
	fi, err := os.Lstat(abs)
	if errors.Is(err, fs.ErrNotExist) {
		p.log.Warn("a state file is gone since the plan", "code", WarnChanged, "path", name)
		return nil
	}
	if err != nil {
		return err
	}
	h := &tar.Header{Name: name, Mode: int64(fi.Mode().Perm()), ModTime: fi.ModTime().Truncate(time.Second)}
	switch {
	case fi.IsDir():
		h.Typeflag, h.Name = tar.TypeDir, name+"/"
		return tw.WriteHeader(h)
	case fi.Mode()&fs.ModeSymlink != 0:
		h.Typeflag = tar.TypeSymlink
		if h.Linkname, err = os.Readlink(abs); err != nil {
			return err
		}
		return tw.WriteHeader(h)
	case !fi.Mode().IsRegular():
		return nil
	}
	h.Typeflag, h.Size = tar.TypeReg, fi.Size()
	f, err := p.open(abs)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }() // a read-only file
	if err := tw.WriteHeader(h); err != nil {
		return err
	}
	n, err := io.CopyN(tw, f, h.Size)
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	if n < h.Size {
		if _, err := io.CopyN(tw, zeros{}, h.Size-n); err != nil {
			return err
		}
	}
	var one [1]byte
	if k, _ := f.Read(one[:]); n < h.Size || k > 0 { // a read error here only hides the warning
		p.log.Warn("a state file changed while it was packed", "code", WarnChanged, "path", name)
	}
	return nil
}

// zeros is a reader of zero bytes. It fills a file that got shorter.
type zeros struct{}

func (zeros) Read(b []byte) (int, error) {
	clear(b)
	return len(b), nil
}

// linkInside is true when a relative link at rel stays in the folder.
func linkInside(rel, target string) bool {
	target = filepath.ToSlash(target)
	if target == "" || path.IsAbs(target) || filepath.IsAbs(filepath.FromSlash(target)) || filepath.VolumeName(filepath.FromSlash(target)) != "" {
		return false
	}
	j := path.Join(path.Dir(rel), target)
	return j != ".." && !strings.HasPrefix(j, "../")
}

// treeSize gives the bytes of a file, or of all files below a folder.
func treeSize(abs string, d fs.DirEntry) (int64, error) {
	if !d.IsDir() {
		fi, err := d.Info()
		if err != nil || !fi.Mode().IsRegular() {
			return 0, err
		}
		return fi.Size(), nil
	}
	var n int64
	err := filepath.WalkDir(abs, func(_ string, e fs.DirEntry, err error) error {
		if err != nil || !e.Type().IsRegular() {
			return err
		}
		fi, err := e.Info()
		if err != nil {
			return err
		}
		n += fi.Size()
		return nil
	})
	return n, err
}
