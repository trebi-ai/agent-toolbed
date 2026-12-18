package toolbed

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/trebi-ai/agent-toolbed/harness"
)

// UninstallOptions configures Uninstall. Purge also removes the home,
// except backups/.
type UninstallOptions struct {
	Purge  bool
	DryRun bool
}

// UninstallReport tells what Uninstall removed and what stays. The paths
// are full paths.
type UninstallReport struct {
	Removed []string             `json:"removed,omitempty"`
	Kept    []string             `json:"kept,omitempty"`
	Hooks   []harness.HookStatus `json:"hooks"`
}

// Uninstall removes the hooks, the entries that it wrote in <home>/bin,
// the folder when it is empty, and the views. A link to a product in
// bin/toolbed and a file that it did not write stay. The config, the
// lock, the manager files, the backups and each installed tool stay. With
// Purge, it asks first and then removes each part of the home except
// backups/, which holds the only copy of the shell files before the first
// edit. It never uninstalls a tool. With DryRun it only reports.
func (b *Bed) Uninstall(ctx context.Context, o UninstallOptions) (UninstallReport, error) {
	dry := o.DryRun || b.dryRun
	if !dry {
		if err := b.writable(); err != nil {
			return UninstallReport{Hooks: []harness.HookStatus{}}, err
		}
	}
	rep := UninstallReport{Hooks: []harness.HookStatus{}}
	if o.Purge && !dry {
		ok, err := b.confirm(ctx, Question{Kind: AskPurge, Subject: b.home.Dir(),
			Text: fmt.Sprintf("Remove %s, except backups/? Each installed tool stays.", b.tilde(b.home.Dir()))})
		if !ok || err != nil {
			return rep, err
		}
	}
	if err := b.removeHooks(ctx, dry, &rep); err != nil {
		return rep, err
	}
	if o.Purge {
		purged, err := b.purge(dry)
		purged.Hooks = rep.Hooks
		return purged, err
	}
	return b.uninstallLinks(dry, rep)
}

// removeHooks removes every hook and records its status.
func (b *Bed) removeHooks(ctx context.Context, dry bool, rep *UninstallReport) error {
	sts, err := b.hooksWithDry(dry).RemoveAll(ctx)
	if err != nil {
		return err
	}
	if sts != nil {
		rep.Hooks = sts
	}
	return nil
}

// uninstallLinks removes the entries in <home>/bin and the views.
func (b *Bed) uninstallLinks(dry bool, rep UninstallReport) (UninstallReport, error) {
	kept, err := b.clearBin(dry)
	if err != nil {
		return rep, err
	}
	rep.Kept = kept
	for _, p := range []string{b.home.Bin(), b.home.Views()} {
		if _, err := os.Stat(p); err != nil || (p == b.home.Bin() && len(kept) > 0) {
			continue
		}
		rep.Removed = append(rep.Removed, p)
		if !dry {
			if err := os.RemoveAll(p); err != nil {
				return rep, fmt.Errorf("remove %s: %w", p, err)
			}
		}
	}
	for _, p := range []string{b.home.Config(), b.home.Lock(), b.home.Managers(), b.home.Layers(), b.home.Backups()} {
		if _, err := os.Stat(p); err == nil {
			rep.Kept = append(rep.Kept, p)
		}
	}
	return rep, nil
}

// clearBin removes the entries of <home>/bin that it wrote and gives the
// paths of the entries that stay.
func (b *Bed) clearBin(dry bool) ([]string, error) {
	bin := NewBin(b.home.Bin(), b.self)
	entries, err := bin.Entries()
	if err != nil {
		return nil, err
	}
	var kept []string
	for _, e := range entries {
		own := b.ours(e) && (e.Command != SelfCommand || len(b.self) == 0 || e.Target == b.self[0])
		switch {
		case !own:
			kept = append(kept, NewBin(b.home.Bin(), b.self).file(e.Command))
		case !dry:
			if err := bin.Remove(e.Command); err != nil {
				return kept, err
			}
		}
	}
	return kept, nil
}

// purge removes each part of the home except backups/.
func (b *Bed) purge(dry bool) (UninstallReport, error) {
	var rep UninstallReport
	des, err := os.ReadDir(b.home.Dir())
	if errors.Is(err, fs.ErrNotExist) {
		return rep, nil
	}
	if err != nil {
		return rep, fmt.Errorf("read %s: %w", b.home.Dir(), err)
	}
	for _, de := range des {
		p := filepath.Join(b.home.Dir(), de.Name())
		if p == b.home.Backups() {
			rep.Kept = append(rep.Kept, p)
			continue
		}
		rep.Removed = append(rep.Removed, p)
		if !dry {
			if err := os.RemoveAll(p); err != nil {
				return rep, fmt.Errorf("remove %s: %w", p, err)
			}
		}
	}
	return rep, nil
}
