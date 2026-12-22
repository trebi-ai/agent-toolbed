package toolbed

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/trebi-ai/agent-toolbed/internal/filelock"
	"github.com/trebi-ai/agent-toolbed/internal/mise"
)

// Exact is one tool at one exact version that a product needs for itself.
// It is not in a layer or the lock, and gets no link or stub in <home>/bin.
type Exact struct {
	Name    string
	Source  Source
	Version string
	// Bin is the command of the program in the install folder.
	Bin    string
	Assets map[Platform]Asset
}

// ExactCopy is the installed copy of an Exact. Path is the program.
type ExactCopy struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Path    string `json:"path"`
}

// ExactOptions configures Exact. Without Install, it only looks.
type ExactOptions struct {
	Install bool
}

// ErrNoAsset means that there is no download for this platform.
var ErrNoAsset = errors.New("toolbed: no download for this platform")

// Exact gives the copy of e. With Install, it installs a missing copy with
// the pinned mise, which checks the SHA-256 of the download, and records it
// as a product copy of this machine.
func (b *Bed) Exact(ctx context.Context, e Exact, o ExactOptions) (ExactCopy, error) {
	le := LockEntry{Version: e.Version, Source: e.Source, Assets: e.Assets}
	res := ExactCopy{Name: e.Name, Version: e.Version}
	find := func() string {
		if dir := b.installDir(ctx, e.Name, le); dir != "" {
			return findCommand(dir, e.Bin)
		}
		return ""
	}
	if res.Path = find(); res.Path != "" {
		return res, nil
	}
	switch {
	case ctx.Err() != nil:
		return ExactCopy{}, ctx.Err()
	case !o.Install || b.dryRun:
		return ExactCopy{}, fmt.Errorf("%w: %s %s is not on this machine", ErrNotFound, e.Name, e.Version)
	case !le.hasAsset(b.platform) && !le.emulated(b.platform):
		return ExactCopy{}, fmt.Errorf("%w: %s %s, %s", ErrNoAsset, e.Name, e.Version, b.platform)
	}
	if err := b.writable(); err != nil {
		return ExactCopy{}, err
	}
	l, err := filelock.Acquire(ctx, filepath.Join(b.home.Cache(), "install.lock"))
	if err != nil {
		return ExactCopy{}, err
	}
	defer func() { _ = l.Release() }() // the install is done
	m, err := b.mise(ctx, true)
	if err != nil {
		return ExactCopy{}, err
	}
	// mise skips a version that another call installed during the wait.
	if err := m.Install(ctx, []mise.Tool{b.miseTool(e.Name, le)}); err != nil {
		return ExactCopy{}, fmt.Errorf("install %s %s: %w", e.Name, e.Version, errors.Join(err, ctx.Err()))
	}
	if res.Path = find(); res.Path == "" {
		return ExactCopy{}, fmt.Errorf("%w: no %s after the install of %s %s", ErrNotFound, e.Bin, e.Name, e.Version)
	}
	st, err := loadMachine(b.home.Machine())
	if err != nil {
		return ExactCopy{}, err
	}
	st.product(res)
	return res, st.save()
}
