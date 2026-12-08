// Package hook adds, removes and checks the entries that put the tools on
// PATH: the marked block in a shell file and the entry in a harness config.
package hook

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/trebi-ai/agent-toolbed/internal/shell"
)

// State is the state of one target.
type State string

// Status is the state of one target and its file. Changed and Backup tell
// what Add or Remove did.
type Status struct {
	Target  string `json:"target"`
	File    string `json:"file"`
	State   State  `json:"state"`
	Note    string `json:"note,omitempty"`
	Changed bool   `json:"changed"`
	Backup  string `json:"backup,omitempty"`
}

// Target is one place that a hook goes: a shell file or a harness config.
// The CLI loops over targets, so a new shell or harness adds a target and
// changes no loop.
type Target interface {
	Name() string
	Add(ctx context.Context) (Status, error)
	Remove(ctx context.Context) (Status, error)
	Status(ctx context.Context) (Status, error)
}

// ShellFile is the marked block in the start file of a shell.
type ShellFile struct {
	shell shell.Shell
	path  string
	self  []string
	ed    *shell.Editor
}

const (
	StateInstalled State = "installed"
	StateMissing   State = "missing"
	StateDuplicate State = "duplicate"
	StateOutdated  State = "outdated"
	// StateUntested is an entry of a harness whose hook was not tested in a
	// live session yet.
	StateUntested State = "untested"
	// StateBroken is a Begin marker with no End marker. No edit guesses
	// where the block ends.
	StateBroken State = "broken"
)

// ErrBroken means that the file has a Begin marker with no End marker.
var ErrBroken = errors.New("hook: a block has no end marker; fix the file by hand")

// NewShellFile makes the target of the shell file at path. self is the argv
// of the CLI that the block runs.
func NewShellFile(s shell.Shell, path string, self []string, ed *shell.Editor) *ShellFile {
	return &ShellFile{shell: s, path: path, self: self, ed: ed}
}

func (f *ShellFile) Name() string { return string(f.shell) }

// Path gives the shell file.
func (f *ShellFile) Path() string { return f.path }

// Add puts one block at the end of the file. A second Add changes nothing.
func (f *ShellFile) Add(_ context.Context) (Status, error) {
	body := f.shell.Line(f.self)
	ed, err := f.ed.Edit(f.path, func(c []byte) ([]byte, bool, error) {
		if _, broken := shell.Count(c); broken {
			return nil, false, ErrBroken
		}
		out, changed := shell.Apply(c, body)
		return out, changed, nil
	})
	if err != nil {
		return f.status(StateBroken), err
	}
	st := f.status(StateInstalled)
	st.Changed, st.Backup = ed.Changed, ed.Backup
	return st, nil
}

// Remove removes the marked lines and nothing else. A file that is empty
// after that goes.
func (f *ShellFile) Remove(_ context.Context) (Status, error) {
	if _, err := os.Stat(f.path); errors.Is(err, fs.ErrNotExist) {
		return f.status(StateMissing), nil
	}
	ed, err := f.ed.Edit(f.path, func(c []byte) ([]byte, bool, error) {
		out, changed := shell.Remove(c)
		return out, changed, nil
	})
	if err != nil {
		return f.status(StateInstalled), err
	}
	// A file that held only the block is almost always a file that Add
	// made. It goes, so the machine is as before.
	if st, serr := os.Stat(ed.Path); ed.Backup != "" && serr == nil && st.Size() == 0 {
		if err := os.Remove(ed.Path); err != nil {
			return f.status(StateMissing), fmt.Errorf("remove %s: %w", ed.Path, err)
		}
	}
	st := f.status(StateMissing)
	if _, broken := shell.Count(f.read()); broken {
		st.State, st.Note = StateBroken, ErrBroken.Error()
	}
	st.Changed, st.Backup = ed.Changed, ed.Backup
	return st, nil
}

// Status counts the blocks and compares the block with the one that Add
// writes.
func (f *ShellFile) Status(_ context.Context) (Status, error) {
	c := f.read()
	n, broken := shell.Count(c)
	body, _ := shell.Body(c)
	switch {
	case broken:
		return f.status(StateBroken), nil
	case n == 0:
		return f.status(StateMissing), nil
	case n > 1:
		st := f.status(StateDuplicate)
		st.Note = fmt.Sprintf("%d agent-toolbed blocks", n)
		return st, nil
	case body != f.shell.Line(f.self)+"\n":
		return f.status(StateOutdated), nil
	}
	return f.status(StateInstalled), nil
}

func (f *ShellFile) status(s State) Status {
	return Status{Target: f.Name(), File: f.path, State: s}
}

// read gives the content of the real file, or nothing.
func (f *ShellFile) read() []byte {
	p := f.path
	if real, err := filepath.EvalSymlinks(p); err == nil {
		p = real
	}
	c, _ := os.ReadFile(p) //nolint:errcheck // a file that cannot be read has no block
	return c
}
