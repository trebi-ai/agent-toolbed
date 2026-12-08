package toolbed

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// UninstallOptions configures Uninstall. Purge also removes the home,
// except backups/.
type UninstallOptions struct {
	Purge bool
}

// UninstallReport tells what Uninstall removed and what stays. The paths
// are full paths.
type UninstallReport struct {
	Removed []string `json:"removed,omitempty"`
	Kept    []string `json:"kept,omitempty"`
}

// Uninstall removes the entries that it wrote in <home>/bin, the folder
// when it is empty, and the views. A link to a product in
// bin/agent-toolbed and a file that it did not write stay. The config, the
// lock, the manager files, the backups and each installed tool stay. With
// Purge, it removes each part of the home except backups/, which holds the
// only copy of the shell files before the first edit. It never uninstalls
// a tool. With DryRun it only reports.
func (b *Bed) Uninstall(_ context.Context, o UninstallOptions) (UninstallReport, error) {
	if !b.dryRun {
		if err := b.writable(); err != nil {
			return UninstallReport{}, err
		}
	}
	if o.Purge {
		return b.purge()
	}
	kept, err := b.clearBin()
	if err != nil {
		return UninstallReport{}, err
	}
	rep := UninstallReport{Kept: kept}
	for _, p := range []string{b.home.Bin(), b.home.Views()} {
		if _, err := os.Stat(p); err != nil || (p == b.home.Bin() && len(kept) > 0) {
			continue
		}
		rep.Removed = append(rep.Removed, p)
		if !b.dryRun {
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
func (b *Bed) clearBin() ([]string, error) {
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
		case !b.dryRun:
			if err := bin.Remove(e.Command); err != nil {
				return kept, err
			}
		}
	}
	return kept, nil
}

// purge removes each part of the home except backups/.
func (b *Bed) purge() (UninstallReport, error) {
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
		if !b.dryRun {
			if err := os.RemoveAll(p); err != nil {
				return rep, fmt.Errorf("remove %s: %w", p, err)
			}
		}
	}
	return rep, nil
}
