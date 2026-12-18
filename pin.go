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
	Tool       string     `json:"tool"`
	From       string     `json:"from"`
	To         string     `json:"to"`
	Local      string     `json:"local"`
	Source     Source     `json:"source,omitempty"`
	Platforms  int        `json:"platforms,omitempty"`
	SecondCopy string     `json:"second_copy,omitempty"`
	Warnings   []string   `json:"warnings,omitempty"`
	Skills     []SkillPin `json:"skills,omitempty"`
}

// SkillPin is one skill that Pin moved from the locked hash to a fresh hash.
type SkillPin struct {
	Skill  string `json:"skill"`
	From   string `json:"from,omitempty"`
	To     string `json:"to"`
	Commit string `json:"commit,omitempty"`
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
// The shell of the user keeps its own copy first. After the version step it
// also fetches each skill of the tool and moves the lock hash of each fresh
// skill.
func (b *Bed) Pin(ctx context.Context, tool string, o PinOptions) (PinResult, error) { //nolint:gocyclo // one branch per version and skill path
	dry := o.DryRun || b.dryRun
	if !dry {
		if err := b.writable(); err != nil {
			return PinResult{}, err
		}
	}
	d, ok := b.Set().Lookup(tool)
	if !ok {
		return PinResult{}, fmt.Errorf("%w: %s is not declared; run `%s add %s`", ErrNotFound, tool, b.name, tool)
	}
	e, ok := b.lock.Entry(tool)
	if !ok || (e.Version == "" && len(e.Skills) == 0) {
		return PinResult{}, fmt.Errorf("%w: %s has no lock entry; run `%s lock %s`", ErrNotFound, tool, b.name, tool)
	}
	res := PinResult{Tool: tool, From: e.Version, To: e.Version}
	if e.Version != "" {
		var mismatch bool
		var err error
		res, mismatch, err = b.pinVersion(ctx, tool, e, o, dry)
		if err != nil {
			return res, err
		}
		if mismatch {
			if o.Keep {
				return res, nil
			}
			pins, changed, err := b.pinSkills(ctx, tool, d, dry)
			if err != nil {
				return res, err
			}
			if changed {
				res.Skills = pins
			}
			return res, nil
		}
	}
	if o.Keep {
		return res, fmt.Errorf("%w: %s", ErrNoMismatch, b.pinMessage(tool, res, e))
	}
	pins, changed, err := b.pinSkills(ctx, tool, d, dry)
	if err != nil {
		return res, err
	}
	if changed {
		res.Skills = pins
		return res, nil
	}
	return res, fmt.Errorf("%w: %s", ErrNoMismatch, b.pinMessage(tool, res, e))
}

// pinMessage gives the text after ErrNoMismatch.
func (b *Bed) pinMessage(tool string, res PinResult, e LockEntry) string {
	if e.Version == "" {
		return tool + " has no mismatch"
	}
	return fmt.Sprintf("%s is %s here and %s in the lock", tool, res.Local, e.Version)
}

// pinVersion runs the version step of Pin.
func (b *Bed) pinVersion(ctx context.Context, tool string, e LockEntry, o PinOptions, dry bool) (PinResult, bool, error) {
	ms, err := b.managers(ctx)
	if err != nil {
		return PinResult{}, false, err
	}
	path := b.findCopy(ctx, ms, tool)
	if path == "" {
		return PinResult{}, false, fmt.Errorf("%w: %s is not on this machine; run `%s sync`", ErrNotFound, tool, b.name)
	}
	pk, err := b.owner(ctx, ms, path)
	if err != nil {
		return PinResult{}, false, err
	}
	if pk.Version == "" {
		return PinResult{}, false, fmt.Errorf("%w: no version found for %s", ErrNotFound, path)
	}
	res := PinResult{Tool: tool, From: e.Version, To: e.Version, Local: pk.Version, Source: e.Source, Platforms: len(e.Assets)}
	if b.accepts(tool, e.Version, pk.Version) {
		return res, false, nil
	}
	st, err := loadMachine(b.home.Machine())
	if err != nil {
		return res, false, err
	}
	if o.Keep {
		return res, true, b.pinKeep(ctx, e, &res, st, dry)
	}
	return res, true, b.pinFollow(ctx, e, &res, st, dry)
}

// pinSkills moves each fresh skill hash in the lock and replaces its store
// copy. A dry run computes the changes and writes nothing.
func (b *Bed) pinSkills(ctx context.Context, tool string, d Declared, dry bool) ([]SkillPin, bool, error) {
	if d.Spec.Skills == nil {
		return nil, false, nil
	}
	oldEntry, _ := b.lock.Entry(tool)
	freshEntry := oldEntry
	freshEntry.Skills = nil
	fetched, cleanup, err := b.fetchSkills(ctx, d, freshEntry)
	if err != nil {
		cleanup()
		return nil, false, err
	}
	defer cleanup()
	changed := map[string]fetchedSkill{}
	var pins []SkillPin
	for _, f := range fetched {
		old := oldEntry.Skills[f.name]
		if old.SHA256 == f.hash {
			continue
		}
		pins = append(pins, SkillPin{Skill: f.name, From: old.SHA256, To: f.hash, Commit: f.commit})
		changed[f.name] = f
	}
	if len(pins) == 0 {
		return nil, false, nil
	}
	slices.SortFunc(pins, func(a, b SkillPin) int { return strings.Compare(a.Skill, b.Skill) })
	if dry {
		return pins, true, nil
	}
	unlock, err := b.beginWrite(ctx)
	if err != nil {
		return nil, false, err
	}
	defer unlock()
	ne, _ := b.lock.Entry(tool)
	if ne.Skills == nil {
		ne.Skills = map[string]LockSkill{}
	} else {
		ne.Skills = maps.Clone(ne.Skills)
	}
	store := b.SkillStore()
	for _, p := range pins {
		f := changed[p.Skill]
		if filepath.Clean(f.dir) != filepath.Clean(store.Path(f.name)) {
			if err := store.Replace(f.name, f.dir); err != nil {
				return nil, false, err
			}
		}
		lk := ne.Skills[f.name]
		lk.SHA256 = f.hash
		if f.commit != "" {
			lk.Commit = f.commit
		}
		ne.Skills[f.name] = lk
	}
	b.lock.Set(tool, ne)
	if err := b.lock.Save(); err != nil {
		return nil, false, err
	}
	return pins, true, nil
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
