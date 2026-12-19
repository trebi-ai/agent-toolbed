package toolbed

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/trebi-ai/agent-toolbed/harness"
	"github.com/trebi-ai/agent-toolbed/internal/fileedit"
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
// bin/toolbed and a file that it did not write stay. Each global instruction
// file that toolbed linked becomes a plain file again. The config, the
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
	if err := b.removePlacedSkills(ctx, dry, &rep); err != nil {
		return rep, err
	}
	if err := b.removeMCPEntries(ctx, dry, &rep); err != nil {
		return rep, err
	}
	if err := b.releaseInstructions(ctx, dry, &rep); err != nil {
		return rep, err
	}
	if o.Purge {
		purged, err := b.purge(dry)
		purged.Removed = append(append([]string{}, rep.Removed...), purged.Removed...)
		purged.Kept = append(append([]string{}, rep.Kept...), purged.Kept...)
		purged.Hooks = rep.Hooks
		return purged, err
	}
	return b.uninstallLinks(dry, rep)
}

// removePlacedSkills removes each owned skill link and each exclude block
// that the placed record lists.
func (b *Bed) removePlacedSkills(ctx context.Context, dry bool, rep *UninstallReport) error {
	p, save, err := b.openPlaced(ctx, dry)
	if err != nil {
		return err
	}
	store := b.home.Skills()
	for _, rec := range slices.Clone(p.Skills) {
		removed, err := removePlacedSkill(rec, store, dry, rep)
		if err != nil {
			_ = save() // release the lock
			return err
		}
		if removed {
			p.DropSkill(rec.Link)
		}
	}
	blk := fileedit.Block{Name: "skills"}
	editor := fileedit.NewEditor(b.home.Backups(), b.env.Home, nil)
	for _, ex := range slices.Clone(p.Excludes) {
		if err := removeExcludeBlock(editor, blk, ex, dry); err != nil {
			_ = save() // release the lock
			return err
		}
		rep.Removed = append(rep.Removed, ex.File)
		p.DropExclude(ex.Repo)
	}
	return save()
}

// removeMCPEntries removes the MCP entries that the record says the tool
// wrote in each target harness.
func (b *Bed) removeMCPEntries(ctx context.Context, dry bool, rep *UninstallReport) error {
	p, save, err := b.openPlaced(ctx, dry)
	if err != nil {
		return err
	}
	ed := fileedit.NewEditor(b.home.Backups(), b.env.Home, nil)
	if dry {
		ed = ed.DryRun()
	}
	facts := b.Facts()
	seen := map[string]bool{}
	for _, id := range harness.MCPTargets() {
		f, ok := facts.MCPFile(id)
		if !ok {
			continue
		}
		ps, err := harness.NewMCPConfig(f, ed, p).Remove(ctx)
		if err != nil {
			_ = save() // release the lock
			return err
		}
		for _, pl := range ps {
			if pl.State == harness.MCPPlacedOK && pl.File != "" && !seen[pl.File] {
				seen[pl.File] = true
				rep.Removed = append(rep.Removed, pl.File)
			}
		}
	}
	return save()
}

// removePlacedSkill removes one owned link or copy and says whether it
// removed it.
func removePlacedSkill(rec harness.PlacedSkill, store string, dry bool, rep *UninstallReport) (bool, error) {
	if rec.Copy {
		return removeSkillCopy(rec, dry, rep)
	}
	return removeSkillLink(rec, store, dry, rep)
}

func removeSkillCopy(rec harness.PlacedSkill, dry bool, rep *UninstallReport) (bool, error) {
	st, err := os.Lstat(rec.Link)
	if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return false, nil
	}
	h1, err1 := SkillHash(os.DirFS(rec.Link))
	h2, err2 := SkillHash(os.DirFS(rec.Target))
	if err1 != nil || err2 != nil || h1 != h2 {
		return false, nil
	}
	if !dry {
		if err := os.RemoveAll(rec.Link); err != nil {
			return false, err
		}
	}
	rep.Removed = append(rep.Removed, rec.Link)
	return true, nil
}

func removeSkillLink(rec harness.PlacedSkill, store string, dry bool, rep *UninstallReport) (bool, error) {
	t, ok := readLinkTarget(rec.Link)
	if !ok || !samePath(t, rec.Target) {
		return false, nil
	}
	allowed := pathUnder(t, store) || (rec.Project != "" && pathUnder(t, rec.Project))
	if !allowed {
		return false, nil
	}
	if !dry {
		if err := os.Remove(rec.Link); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return false, err
		}
	}
	rep.Removed = append(rep.Removed, rec.Link)
	return true, nil
}

func removeExcludeBlock(editor *fileedit.Editor, blk fileedit.Block, ex harness.PlacedExclude, dry bool) error {
	if dry {
		return nil
	}
	_, err := editor.Edit(ex.File, func(c []byte) ([]byte, bool, error) {
		out, changed := blk.Remove(c)
		return out, changed, nil
	})
	return err
}

func readLinkTarget(link string) (string, bool) {
	t, err := os.Readlink(link)
	if err != nil {
		return "", false
	}
	if !filepath.IsAbs(t) {
		t = filepath.Join(filepath.Dir(link), t)
	}
	return filepath.Clean(t), true
}

func pathUnder(path, root string) bool {
	if root == "" {
		return false
	}
	rel, err := filepath.Rel(absPathFor(root), absPathFor(path))
	if err != nil || filepath.IsAbs(rel) || rel == "." {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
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
	rep.Kept = append(rep.Kept, kept...)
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
