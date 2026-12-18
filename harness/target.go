package harness

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/trebi-ai/agent-toolbed/internal/fileedit"
)

// HookState is the state of one target.
type HookState string

// HookStatus is the state of one target and its file. Changed and Backup
// tell what Add or Remove did. Error is a target error, so one bad target
// does not stop the others.
type HookStatus struct {
	Target  string    `json:"target"`
	File    string    `json:"file"`
	State   HookState `json:"state"`
	Note    string    `json:"note,omitempty"`
	Changed bool      `json:"changed"`
	Backup  string    `json:"backup,omitempty"`
	Error   string    `json:"error,omitempty"`
}

// target is one place that a hook goes: a shell file or a harness config.
type target interface {
	Name() string
	Add(ctx context.Context) (HookStatus, error)
	Remove(ctx context.Context) (HookStatus, error)
	Status(ctx context.Context) (HookStatus, error)
}

// shellFile is the marked block in the start file of a shell.
type shellFile struct {
	shell Shell
	path  string
	self  []string
	ed    *fileedit.Editor
}

const (
	HookInstalled HookState = "installed"
	HookMissing   HookState = "missing"
	HookDuplicate HookState = "duplicate"
	HookOutdated  HookState = "outdated"
	// HookUntested is an entry of a harness whose hook was not tested in a
	// live session yet.
	HookUntested HookState = "untested"
	// HookBroken is a Begin marker with no End marker. No edit guesses
	// where the block ends.
	HookBroken HookState = "broken"
)

// ErrBroken means that the file has a Begin marker with no End marker.
var ErrBroken = errors.New("hook: a block has no end marker; fix the file by hand")

// newShellFile makes the target of the shell file at path. self is the argv
// of the CLI that the block runs.
func newShellFile(s Shell, path string, self []string, ed *fileedit.Editor) *shellFile {
	return &shellFile{shell: s, path: path, self: self, ed: ed}
}

func (f *shellFile) Name() string { return string(f.shell) }

// Path gives the shell file.
func (f *shellFile) Path() string { return f.path }

// Add puts one block at the end of the file. A second Add changes nothing.
func (f *shellFile) Add(_ context.Context) (HookStatus, error) {
	body := f.shell.Line(f.self)
	blk := fileedit.Block{}
	ed, err := f.ed.Edit(f.path, func(c []byte) ([]byte, bool, error) {
		if _, broken := blk.Count(c); broken {
			return nil, false, ErrBroken
		}
		out, changed := blk.Apply(c, body)
		return out, changed, nil
	})
	if err != nil {
		return f.status(HookBroken), err
	}
	st := f.status(HookInstalled)
	st.Changed, st.Backup = ed.Changed, ed.Backup
	return st, nil
}

// Remove removes the marked lines and nothing else. A file that is empty
// after that goes.
func (f *shellFile) Remove(_ context.Context) (HookStatus, error) {
	if _, err := os.Stat(f.path); errors.Is(err, fs.ErrNotExist) {
		return f.status(HookMissing), nil
	}
	blk := fileedit.Block{}
	ed, err := f.ed.Edit(f.path, func(c []byte) ([]byte, bool, error) {
		out, changed := blk.Remove(c)
		return out, changed, nil
	})
	if err != nil {
		return f.status(HookInstalled), err
	}
	// A file that held only the block is almost always a file that Add
	// made. It goes, so the machine is as before.
	if st, serr := os.Stat(ed.Path); ed.Backup != "" && serr == nil && st.Size() == 0 {
		if err := os.Remove(ed.Path); err != nil {
			return f.status(HookMissing), fmt.Errorf("remove %s: %w", ed.Path, err)
		}
	}
	st := f.status(HookMissing)
	if _, broken := blk.Count(f.read()); broken {
		st.State, st.Note = HookBroken, ErrBroken.Error()
	}
	st.Changed, st.Backup = ed.Changed, ed.Backup
	return st, nil
}

// Status counts the blocks and compares the block with the one that Add
// writes.
func (f *shellFile) Status(_ context.Context) (HookStatus, error) {
	c := f.read()
	blk := fileedit.Block{}
	n, broken := blk.Count(c)
	body, _ := blk.Body(c)
	switch {
	case broken:
		return f.status(HookBroken), nil
	case n == 0:
		return f.status(HookMissing), nil
	case n > 1:
		st := f.status(HookDuplicate)
		st.Note = fmt.Sprintf("%d toolbed blocks", n)
		return st, nil
	case body != f.shell.Line(f.self)+"\n":
		return f.status(HookOutdated), nil
	}
	return f.status(HookInstalled), nil
}

func (f *shellFile) status(s HookState) HookStatus {
	return HookStatus{Target: f.Name(), File: f.path, State: s}
}

// read gives the content of the real file, or nothing.
func (f *shellFile) read() []byte {
	p := f.path
	if real, err := filepath.EvalSymlinks(p); err == nil {
		p = real
	}
	c, _ := os.ReadFile(p) //nolint:errcheck // a file that cannot be read has no block
	return c
}
