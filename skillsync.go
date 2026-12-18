package toolbed

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"time"
)

// SkillAction is what sync does for one skill.
type SkillAction string

// The actions of the skill step.
const (
	SkillNew            SkillAction = "new"
	SkillSame           SkillAction = "same"
	SkillFollowed       SkillAction = "followed"
	SkillChanged        SkillAction = "changed"
	SkillVersionChanged SkillAction = "version_changed"
	SkillFailed         SkillAction = "failed"
	SkillSkipped        SkillAction = "skipped"
)

// ErrSkillClash means that two tools give one skill name.
var ErrSkillClash = errors.New("toolbed: two tools give one skill")

// SkillResult is the outcome of the skill step for one skill.
type SkillResult struct {
	Tool   string      `json:"tool"`
	Skill  string      `json:"skill"`
	Kind   SkillKind   `json:"kind"`
	Action SkillAction `json:"action"`
	Locked string      `json:"locked,omitempty"`
	Fresh  string      `json:"fresh,omitempty"`
	Commit string      `json:"commit,omitempty"`
	Err    error       `json:"-"`
	Notes  []string    `json:"notes,omitempty"`
}

// MarshalJSON writes Err as text.
func (r SkillResult) MarshalJSON() ([]byte, error) {
	v := struct {
		Tool   string      `json:"tool"`
		Skill  string      `json:"skill"`
		Kind   SkillKind   `json:"kind"`
		Action SkillAction `json:"action"`
		Locked string      `json:"locked,omitempty"`
		Fresh  string      `json:"fresh,omitempty"`
		Commit string      `json:"commit,omitempty"`
		Error  string      `json:"error,omitempty"`
		Notes  []string    `json:"notes,omitempty"`
	}{Tool: r.Tool, Skill: r.Skill, Kind: r.Kind, Action: r.Action,
		Locked: r.Locked, Fresh: r.Fresh, Commit: r.Commit, Notes: r.Notes}
	if r.Err != nil {
		v.Error = r.Err.Error()
	}
	return json.Marshal(v)
}

// syncSkills gets the skills of each declared tool into the store and
// keeps their hashes in the lock. A skill error goes into its result.
func (b *Bed) syncSkills(ctx context.Context, set Set, o SyncOptions, rep *SyncReport) error {
	tools := orderedSkillTools(set.Tools())
	if len(tools) == 0 {
		return nil
	}
	st, err := loadMachine(b.home.Machine())
	if err != nil {
		return err
	}
	if o.DryRun || b.dryRun {
		for _, d := range tools {
			e, _ := b.lock.Entry(d.Name)
			rep.Skills = append(rep.Skills, drySkillResults(d, e)...)
		}
		return nil
	}
	unlock, err := b.beginWrite(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	seen := map[string]string{}
	lockChanged := false
	now := time.Now()
	for _, d := range tools {
		changed, err := b.syncToolSkills(ctx, d, seen, st, now, rep)
		if err != nil {
			return err
		}
		if changed {
			lockChanged = true
		}
	}
	if lockChanged {
		if err := b.lock.Save(); err != nil {
			return err
		}
		rep.LockChanged = true
	}
	return st.save()
}

// syncToolSkills runs the skill step for one tool. It gives true when the
// lock entry changed.
func (b *Bed) syncToolSkills(ctx context.Context, d Declared, seen map[string]string, st *machineState, now time.Time, rep *SyncReport) (bool, error) {
	e, _ := b.lock.Entry(d.Name)
	if e.Skills != nil {
		e.Skills = maps.Clone(e.Skills)
	}
	fetched, cleanup, err := b.fetchSkills(ctx, d, e)
	if err != nil {
		cleanup()
		rep.Skills = append(rep.Skills, SkillResult{Tool: d.Name, Skill: d.Name,
			Kind: d.Spec.Skills.Kind(), Action: SkillFailed, Err: err})
		return false, nil
	}
	changed := false
	for _, f := range fetched {
		if owner, clash := seen[f.name]; clash {
			rep.Skills = append(rep.Skills, SkillResult{Tool: d.Name, Skill: f.name,
				Kind: d.Spec.Skills.Kind(), Action: SkillFailed,
				Err: fmt.Errorf("%w: %s is also from %s", ErrSkillClash, f.name, owner)})
			continue
		}
		seen[f.name] = d.Name
		res, ch := b.applySkill(ctx, d, &e, f, st, now)
		if ch {
			changed = true
		}
		if res.Action == SkillFollowed {
			b.emit(Event{Kind: EventSkillChanged, Command: "sync", Tool: d.Name,
				Text: fmt.Sprintf("%s: new content, %s", f.name, followReason(d.Spec.Skills.Kind()))})
		}
		rep.Skills = append(rep.Skills, res)
	}
	cleanup()
	if changed {
		b.lock.Set(d.Name, e)
	}
	return changed, nil
}

// orderedSkillTools keeps the tools with a skill part, in layer order.
func orderedSkillTools(tools []Declared) []Declared {
	var out []Declared
	for _, d := range tools {
		if d.Spec.Skills != nil {
			out = append(out, d)
		}
	}
	slices.SortStableFunc(out, func(a, b Declared) int {
		if c := cmp.Compare(slices.Index(layerNames(), a.Layer), slices.Index(layerNames(), b.Layer)); c != 0 {
			return c
		}
		return cmp.Compare(a.Name, b.Name)
	})
	return out
}

// drySkillResults gives the skipped results of one tool in a dry run.
func drySkillResults(d Declared, e LockEntry) []SkillResult {
	kind := d.Spec.Skills.Kind()
	keys := slices.Sorted(maps.Keys(e.Skills))
	if len(keys) == 0 {
		keys = []string{d.Name}
	}
	out := make([]SkillResult, 0, len(keys))
	for _, k := range keys {
		out = append(out, SkillResult{Tool: d.Name, Skill: k, Kind: kind,
			Action: SkillSkipped, Locked: e.Skills[k].SHA256, Notes: []string{"dry run"}})
	}
	return out
}

func followReason(k SkillKind) string {
	if k == SkillOwn {
		return "the own copy changed"
	}
	return "the local folder changed"
}

// applySkill applies the skill rules to one fetched skill.
func (b *Bed) applySkill(ctx context.Context, d Declared, e *LockEntry, f fetchedSkill, st *machineState, now time.Time) (SkillResult, bool) {
	kind := d.Spec.Skills.Kind()
	res := SkillResult{Tool: d.Name, Skill: f.name, Kind: kind, Fresh: f.hash, Commit: f.commit}
	if e.Skills == nil {
		e.Skills = map[string]LockSkill{}
	}
	old := e.Skills[f.name]
	res.Locked = old.SHA256
	var changed bool
	switch {
	case kind == SkillGitHub && old.Commit != "" && old.SHA256 != f.hash:
		res.Action = SkillFailed
		res.Err = fmt.Errorf("skill %s: the fetched hash %s differs from the lock %s", f.name, f.hash, old.SHA256)
		res.Commit = old.Commit
	case old.SHA256 == "":
		res, changed = b.skillNew(e, f, res)
	case old.SHA256 == f.hash:
		res, changed = b.skillSame(e, f, kind, old, res)
	case kind == SkillOwn || kind == SkillLocal:
		res, changed = b.skillFollow(e, f, res)
	default:
		res = b.skillChanged(ctx, d, e, f, old, res, st)
	}
	st.seeSkill(f.name, skillSeen{Tool: d.Name, Fresh: f.hash, Version: e.Version, At: now})
	return res, changed
}

func (b *Bed) skillNew(e *LockEntry, f fetchedSkill, res SkillResult) (SkillResult, bool) {
	if err := b.storeSkill(f); err != nil {
		res.Action, res.Err = SkillFailed, err
		return res, false
	}
	e.Skills[f.name] = LockSkill{SHA256: f.hash, Commit: f.commit}
	res.Action = SkillNew
	return res, true
}

func (b *Bed) skillSame(e *LockEntry, f fetchedSkill, kind SkillKind, old LockSkill, res SkillResult) (SkillResult, bool) {
	res.Action = SkillSame
	if !b.SkillStore().Has(f.name) {
		if err := b.storeSkill(f); err != nil {
			res.Action, res.Err = SkillFailed, err
			return res, false
		}
	}
	res.Commit = cmp.Or(f.commit, old.Commit)
	if kind == SkillGitHub && old.Commit == "" && f.commit != "" {
		e.Skills[f.name] = LockSkill{SHA256: old.SHA256, Commit: f.commit}
		return res, true
	}
	return res, false
}

func (b *Bed) skillFollow(e *LockEntry, f fetchedSkill, res SkillResult) (SkillResult, bool) {
	if err := b.storeSkill(f); err != nil {
		res.Action, res.Err = SkillFailed, err
		return res, false
	}
	e.Skills[f.name] = LockSkill{SHA256: f.hash}
	res.Action, res.Commit = SkillFollowed, ""
	return res, true
}

func (b *Bed) skillChanged(ctx context.Context, d Declared, e *LockEntry, f fetchedSkill, old LockSkill, res SkillResult, st *machineState) SkillResult {
	if b.skillVersionChanged(ctx, d, *e, f.name, st) {
		res.Action = SkillVersionChanged
	} else {
		res.Action = SkillChanged
	}
	if !b.SkillStore().Has(f.name) {
		if err := b.storeSkill(f); err != nil {
			res.Action, res.Err = SkillFailed, err
			return res
		}
		res.Notes = append(res.Notes, "no locked copy here")
	}
	res.Commit = cmp.Or(old.Commit, f.commit)
	return res
}

func (b *Bed) storeSkill(f fetchedSkill) error {
	store := b.SkillStore()
	if filepath.Clean(f.dir) == filepath.Clean(store.Path(f.name)) {
		return nil
	}
	return store.Replace(f.name, f.dir)
}

// skillVersionChanged is true when the tool of the lock is not the tool
// that gave the skill.
func (b *Bed) skillVersionChanged(ctx context.Context, d Declared, e LockEntry, skill string, st *machineState) bool {
	if e.Version == "" {
		return false
	}
	if old, ok := st.Skills[skill]; ok && old.Tool == d.Name && old.Version != "" && old.Version != e.Version {
		return true
	}
	if local := b.localToolVersion(ctx, d); local != "" && local != e.Version {
		return true
	}
	return false
}

// localToolVersion gives the version of the local copy of a tool, or
// empty when it is not known.
func (b *Bed) localToolVersion(ctx context.Context, d Declared) string {
	ms, err := b.managers(ctx)
	if err != nil {
		return ""
	}
	p := b.findCopy(ctx, ms, d.Name)
	if p == "" {
		return ""
	}
	pk, err := b.owner(ctx, ms, p)
	if err != nil {
		return ""
	}
	return pk.Version
}
