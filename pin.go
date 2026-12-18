package toolbed

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/trebi-ai/agent-toolbed/internal/filelock"
	"github.com/trebi-ai/agent-toolbed/internal/mise"
)

// PinOptions configures Pin. Keep keeps the locked version as a second
// copy for strict runs. Without it, the lock follows this machine.
type PinOptions struct {
	Keep   bool
	DryRun bool
}

// PinResult is what Pin changed, or would change with DryRun. From is the
// locked version before. To is the locked version after; with Keep it stays
// the same. Local is the version of the copy of this machine. SecondCopy is
// the file of the kept version.
type PinResult struct {
	Tool       string   `json:"tool"`
	From       string   `json:"from"`
	To         string   `json:"to"`
	Local      string   `json:"local"`
	Source     Source   `json:"source,omitempty"`
	Platforms  int      `json:"platforms,omitempty"`
	SecondCopy string   `json:"second_copy,omitempty"`
	Warnings   []string `json:"warnings,omitempty"`
}

var (
	// ErrNoMismatch means that the version_match of the tool accepts the
	// local copy, so there is nothing to pin.
	ErrNoMismatch = errors.New("toolbed: the local version agrees with the lock")
	// ErrSystemOnly means that only a system manager has the tool, so no
	// second copy of the locked version is possible.
	ErrSystemOnly = errors.New("toolbed: only a system manager has this tool")
)

// Pin ends a mismatch by a choice of the user. Without Keep, the lock
// moves to the local version and locks its downloads again; other machines
// get it at their next sync. With Keep, the lock stays, the pinned mise
// installs the locked version, and the link in <home>/bin points to it.
// The shell of the user keeps its own copy first.
func (b *Bed) Pin(ctx context.Context, tool string, o PinOptions) (PinResult, error) {
	dry := o.DryRun || b.dryRun
	if !dry {
		if err := b.writable(); err != nil {
			return PinResult{}, err
		}
	}
	if _, ok := b.Set().Lookup(tool); !ok {
		return PinResult{}, fmt.Errorf("%w: %s is not declared; run `%s add %s`", ErrNotFound, tool, b.name, tool)
	}
	e, ok := b.lock.Entry(tool)
	if !ok || e.Version == "" {
		return PinResult{}, fmt.Errorf("%w: %s has no lock entry; run `%s lock %s`", ErrNotFound, tool, b.name, tool)
	}
	ms, err := b.managers(ctx)
	if err != nil {
		return PinResult{}, err
	}
	path := b.findCopy(ctx, ms, tool)
	if path == "" {
		return PinResult{}, fmt.Errorf("%w: %s is not on this machine; run `%s sync`", ErrNotFound, tool, b.name)
	}
	pk, err := b.owner(ctx, ms, path)
	if err != nil {
		return PinResult{}, err
	}
	if pk.Version == "" {
		return PinResult{}, fmt.Errorf("%w: no version found for %s", ErrNotFound, path)
	}
	res := PinResult{Tool: tool, From: e.Version, To: e.Version, Local: pk.Version, Source: e.Source, Platforms: len(e.Assets)}
	if b.accepts(tool, e.Version, pk.Version) {
		return res, fmt.Errorf("%w: %s is %s here and %s in the lock", ErrNoMismatch, tool, pk.Version, e.Version)
	}
	st, err := loadMachine(b.home.Machine())
	if err != nil {
		return res, err
	}
	if o.Keep {
		return res, b.pinKeep(ctx, e, &res, st, dry)
	}
	return res, b.pinFollow(ctx, e, &res, st, dry)
}

// pinFollow moves the lock to the local version.
func (b *Bed) pinFollow(ctx context.Context, e LockEntry, res *PinResult, st *machineState, dry bool) error {
	platforms := slices.Sorted(maps.Keys(e.Assets))
	lr, err := b.LockTools(ctx, LockOptions{Tools: []string{res.Tool}, Platforms: platforms, DryRun: dry})
	if err != nil {
		return err
	}
	res.Warnings = lr.Warnings
	if len(lr.Changes) != 1 {
		return fmt.Errorf("lock %s %s: %s", res.Tool, res.Local, strings.Join(lr.Warnings, "; "))
	}
	c := lr.Changes[0]
	res.To, res.Source, res.Platforms = c.To, c.Source, c.Platforms
	if dry {
		return nil
	}
	st.keep(res.Tool, "")
	if err := st.save(); err != nil {
		return err
	}
	_, err = b.Reconcile(ctx)
	return err
}

// pinKeep installs the locked version as a second copy and links it.
func (b *Bed) pinKeep(ctx context.Context, e LockEntry, res *PinResult, st *machineState, dry bool) error {
	switch {
	case e.Source.System():
		return fmt.Errorf("%w: %s cannot keep %s; run `%s pin %s` to follow this machine",
			ErrSystemOnly, res.Tool, e.Version, b.name, res.Tool)
	case !e.Source.UserSpace():
		return fmt.Errorf("%w: %s has no exact source in the lock; run `%s add %s --from <source>`", ErrNotFound, res.Tool, b.name, res.Tool)
	case e.Source.binary() && !e.hasAsset(b.platform):
		return fmt.Errorf("%w: the lock has no download of %s for %s; run `%s lock %s`", ErrNotFound, res.Tool, b.platform, b.name, res.Tool)
	}
	if dry {
		return nil
	}
	l, err := filelock.Acquire(ctx, filepath.Join(b.home.Cache(), "install.lock"))
	if err != nil {
		return err
	}
	defer func() { _ = l.Release() }() // the install is done
	m, err := b.mise(ctx, true)
	if err != nil {
		return err
	}
	if err := m.Install(ctx, []mise.Tool{b.miseTool(res.Tool, e)}); err != nil {
		return fmt.Errorf("install %s %s: %w", res.Tool, e.Version, err)
	}
	st.keep(res.Tool, e.Version)
	if err := st.save(); err != nil {
		return err
	}
	if _, err := b.Reconcile(ctx); err != nil {
		return err
	}
	res.SecondCopy = b.linkOf(res.Tool)
	return nil
}
