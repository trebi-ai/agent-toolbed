//go:build windows

package toolbed

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/trebi-ai/agent-toolbed/internal/shimfile"
)

// ShimProgram is the file name of the shim program. It is next to the
// program of Self: the release zip holds both, and go install puts both
// in one folder.
const ShimProgram = "agent-toolbed-shim.exe"

// forwarderMarker starts each .cmd forwarder. The number is the format.
const forwarderMarker = "@rem agent-toolbed forwarder 1"

// ErrNoShim means that the shim program is not next to this program.
var ErrNoShim = errors.New("toolbed: no " + ShimProgram + " next to this program")

func (b Bin) entries() ([]BinEntry, error) {
	des, err := os.ReadDir(b.dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", b.dir, err)
	}
	byCmd := map[string]BinEntry{}
	for _, de := range des {
		name := de.Name()
		if strings.HasPrefix(name, ".") || de.IsDir() {
			continue
		}
		ext := strings.ToLower(filepath.Ext(name))
		cmd := strings.TrimSuffix(name, filepath.Ext(name))
		p := filepath.Join(b.dir, name)
		switch ext {
		case shimfile.Ext:
			s, err := shimfile.Read(p)
			if err != nil {
				byCmd[cmd] = BinEntry{Command: cmd}
				continue
			}
			byCmd[cmd] = BinEntry{Command: cmd, Target: s.Target, Tool: s.Tool, Stub: s.Target == ""}
			continue
		case ".cmd":
			if t, ok := forwarderTarget(p); ok {
				byCmd[cmd] = BinEntry{Command: cmd, Target: t}
				continue
			}
		case ".exe", ".bat":
		default:
			cmd = name
		}
		if _, ok := byCmd[cmd]; !ok {
			byCmd[cmd] = BinEntry{Command: cmd}
		}
	}
	out := make([]BinEntry, 0, len(byCmd))
	for _, e := range byCmd {
		out = append(out, e)
	}
	slices.SortFunc(out, func(x, y BinEntry) int { return strings.Compare(x.Command, y.Command) })
	return out, nil
}

// link writes the sidecar with the target, then makes <command>.exe a
// hard link to the shim. A .cmd or .bat target gets a .cmd forwarder, as
// a batch file cannot run as a child of the shim with the same quotes.
func (b Bin) link(command, target string) error {
	if err := os.MkdirAll(b.dir, 0o700); err != nil {
		return fmt.Errorf("make %s: %w", b.dir, err)
	}
	if ext := strings.ToLower(filepath.Ext(target)); ext == ".cmd" || ext == ".bat" {
		text := forwarderMarker + "\r\n@\"" + target + "\" %*\r\n"
		if err := writeFileMode(b.path(command, ".cmd"), []byte(text), 0o600); err != nil {
			return fmt.Errorf("link %s: %w", command, err)
		}
		return b.removeFiles(command, ".exe", shimfile.Ext)
	}
	if err := (shimfile.Sidecar{Target: target}).Write(b.path(command, shimfile.Ext)); err != nil {
		return fmt.Errorf("link %s: %w", command, err)
	}
	if err := b.linkExe(command); err != nil {
		return err
	}
	return b.removeFiles(command, ".cmd")
}

// stub writes a sidecar with no target: the shim asks self to install the
// tool, then runs the target that the install wrote.
func (b Bin) stub(command, tool string) error {
	if err := os.MkdirAll(b.dir, 0o700); err != nil {
		return fmt.Errorf("make %s: %w", b.dir, err)
	}
	s := shimfile.Sidecar{Tool: tool, Stub: "stub"}
	if len(b.self) > 0 {
		s.Toolbed = b.self[0]
	}
	if err := s.Write(b.path(command, shimfile.Ext)); err != nil {
		return fmt.Errorf("stub %s: %w", command, err)
	}
	if err := b.linkExe(command); err != nil {
		return err
	}
	return b.removeFiles(command, ".cmd")
}

// remove removes the shim, the sidecar and the forwarder. A shim that runs
// cannot go, so it moves to .trash; the next sync removes it.
func (b Bin) remove(command string) error {
	exe := b.path(command, ".exe")
	if err := os.Remove(exe); err != nil && !errors.Is(err, fs.ErrNotExist) {
		if err := b.trash(exe); err != nil {
			return fmt.Errorf("remove %s: %w", command, err)
		}
	}
	return b.removeFiles(command, shimfile.Ext, ".cmd")
}

// target gives the target of the sidecar or of the forwarder of command.
func (b Bin) target(command string) (string, bool) {
	if s, err := shimfile.Read(b.path(command, shimfile.Ext)); err == nil && s.Target != "" {
		return s.Target, true
	}
	return forwarderTarget(b.path(command, ".cmd"))
}

// prepare runs before Reconcile writes: it removes the old shims in .trash
// and puts in the shim of this build.
func (b Bin) prepare() {
	if des, err := os.ReadDir(b.trashDir()); err == nil {
		for _, de := range des {
			_ = os.Remove(filepath.Join(b.trashDir(), de.Name())) // a shim that still runs goes next time
		}
	}
	if ok, err := b.shimCurrent(); err == nil && !ok {
		if err := b.refreshShim(); err != nil {
			_ = err // the old shim still works; doctor reports it
		}
	}
}

// shimCurrent is true when bin\.shim\shim.exe is the shim of this build,
// or when there is no shim yet.
func (b Bin) shimCurrent() (bool, error) {
	have, err := os.ReadFile(b.shimPath())
	if errors.Is(err, fs.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("read %s: %w", b.shimPath(), err)
	}
	src, err := b.shimSource()
	if err != nil {
		return true, nil //nolint:nilerr // with no new shim, the shim in bin is the best one
	}
	want, err := os.ReadFile(src)
	if err != nil {
		return false, fmt.Errorf("read %s: %w", src, err)
	}
	return bytes.Equal(have, want), nil
}

// refreshShim puts the shim of this build in .shim, and links each shim
// again. The old shim moves to .trash, so a shim that runs keeps its file.
func (b Bin) refreshShim() error {
	src, err := b.shimSource()
	if err != nil {
		return err
	}
	if err := b.copyShim(src); err != nil {
		return err
	}
	entries, err := b.entries()
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.Target != "" || e.Stub {
			if _, err := os.Stat(b.path(e.Command, ".exe")); err == nil {
				if err := b.linkExe(e.Command); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// linkExe makes <command>.exe a hard link to the shim, or a copy when the
// file system has no hard links. A shim that runs moves to .trash first.
func (b Bin) linkExe(command string) error {
	if err := b.ensureShim(); err != nil {
		return err
	}
	exe := b.path(command, ".exe")
	shim, err := os.Stat(b.shimPath())
	if err != nil {
		return fmt.Errorf("link %s: %w", command, err)
	}
	if cur, err := os.Stat(exe); err == nil && os.SameFile(cur, shim) {
		return nil
	}
	tmp := filepath.Join(b.dir, fmt.Sprintf(".%s.%d.%d.exe", command, os.Getpid(), time.Now().UnixNano()))
	if err := os.Link(b.shimPath(), tmp); err != nil {
		if err := copyFile(b.shimPath(), tmp); err != nil {
			return fmt.Errorf("link %s: %w", command, err)
		}
	}
	if err := os.Rename(tmp, exe); err != nil {
		if terr := b.trash(exe); terr == nil {
			err = os.Rename(tmp, exe)
		}
		if err != nil {
			_ = os.Remove(tmp) // the rename error wins
			return fmt.Errorf("link %s: %w", command, err)
		}
	}
	return nil
}

// ensureShim copies the shim program to .shim\shim.exe when it is not
// there.
func (b Bin) ensureShim() error {
	if fileExists(b.shimPath()) {
		return nil
	}
	src, err := b.shimSource()
	if err != nil {
		return err
	}
	return b.copyShim(src)
}

// copyShim copies src to .shim\shim.exe through a temporary file. The old
// shim moves to .trash.
func (b Bin) copyShim(src string) error {
	dir := filepath.Dir(b.shimPath())
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("make %s: %w", dir, err)
	}
	tmp := b.shimPath() + ".new"
	if err := copyFile(src, tmp); err != nil {
		return fmt.Errorf("copy the shim: %w", err)
	}
	if fileExists(b.shimPath()) {
		if err := b.trash(b.shimPath()); err != nil {
			return fmt.Errorf("copy the shim: %w", err)
		}
	}
	if err := os.Rename(tmp, b.shimPath()); err != nil {
		return fmt.Errorf("copy the shim: %w", err)
	}
	return nil
}

// shimSource gives the shim program next to the program of self.
func (b Bin) shimSource() (string, error) {
	if len(b.self) == 0 || !filepath.IsAbs(b.self[0]) {
		return "", ErrNoShim
	}
	p := filepath.Join(filepath.Dir(b.self[0]), ShimProgram)
	if !fileExists(p) {
		return "", fmt.Errorf("%w: %s", ErrNoShim, p)
	}
	return p, nil
}

// trash moves a file to .trash with a unique name.
func (b Bin) trash(p string) error {
	if err := os.MkdirAll(b.trashDir(), 0o700); err != nil {
		return fmt.Errorf("make %s: %w", b.trashDir(), err)
	}
	ext := filepath.Ext(p)
	dst := filepath.Join(b.trashDir(), fmt.Sprintf("%s-%d%s", strings.TrimSuffix(filepath.Base(p), ext), time.Now().UnixNano(), ext))
	if err := os.Rename(p, dst); err != nil {
		return fmt.Errorf("move %s to %s: %w", p, b.trashDir(), err)
	}
	return nil
}

func (b Bin) removeFiles(command string, exts ...string) error {
	for _, ext := range exts {
		if err := os.Remove(b.path(command, ext)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("remove %s: %w", command, err)
		}
	}
	return nil
}

// file gives the file of a command in bin: the shim, the forwarder, or a
// file of another program.
func (b Bin) file(command string) string {
	for _, ext := range []string{".exe", ".cmd", ".bat"} {
		if p := b.path(command, ext); fileExists(p) {
			return p
		}
	}
	return filepath.Join(b.dir, command)
}

func (b Bin) path(command, ext string) string { return filepath.Join(b.dir, command+ext) }
func (b Bin) shimPath() string                { return filepath.Join(b.dir, ".shim", "shim.exe") }
func (b Bin) trashDir() string                { return filepath.Join(b.dir, ".trash") }

// forwarderTarget reads the target of a .cmd forwarder.
func forwarderTarget(p string) (string, bool) {
	data, err := os.ReadFile(p)
	if err != nil || !bytes.HasPrefix(data, []byte(forwarderMarker+"\r\n@\"")) {
		return "", false
	}
	rest := string(data[len(forwarderMarker)+4:])
	t, _, ok := strings.Cut(rest, "\" %*")
	return t, ok
}

func copyFile(src, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, data, 0o700) //nolint:gosec // a program must run
}
