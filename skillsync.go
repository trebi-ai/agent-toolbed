package toolbed

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/trebi-ai/agent-toolbed/harness"
	"github.com/trebi-ai/agent-toolbed/internal/fileedit"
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
	Tool   string              `json:"tool"`
	Skill  string              `json:"skill"`
	Kind   SkillKind           `json:"kind"`
	Action SkillAction         `json:"action"`
	Locked string              `json:"locked,omitempty"`
	Fresh  string              `json:"fresh,omitempty"`
	Commit string              `json:"commit,omitempty"`
	Err    error               `json:"-"`
	Notes  []string            `json:"notes,omitempty"`
	Links  []harness.SkillLink `json:"links,omitempty"`
}

// MarshalJSON writes Err as text.
func (r SkillResult) MarshalJSON() ([]byte, error) {
	v := struct {
		Tool   string              `json:"tool"`
		Skill  string              `json:"skill"`
		Kind   SkillKind           `json:"kind"`
		Action SkillAction         `json:"action"`
		Locked string              `json:"locked,omitempty"`
		Fresh  string              `json:"fresh,omitempty"`
		Commit string              `json:"commit,omitempty"`
		Error  string              `json:"error,omitempty"`
		Notes  []string            `json:"notes,omitempty"`
		Links  []harness.SkillLink `json:"links,omitempty"`
	}{Tool: r.Tool, Skill: r.Skill, Kind: r.Kind, Action: r.Action,
		Locked: r.Locked, Fresh: r.Fresh, Commit: r.Commit, Notes: r.Notes, Links: r.Links}
	if r.Err != nil {
		v.Error = r.Err.Error()
	}
	return json.Marshal(v)
}

// syncSkills gets the skills of each declared tool into the store and
// keeps their hashes in the lock. A skill error goes into its result.
func (b *Bed) syncSkills(ctx context.Context, set Set, o SyncOptions, rep *SyncReport) error {
	tools := orderedSkillTools(set.Tools())
	dry := o.DryRun || b.dryRun
	if len(tools) > 0 {
		st, err := loadMachine(b.home.Machine())
		if err != nil {
			return err
		}
		if dry {
			for _, d := range tools {
				e, _ := b.lock.Entry(d.Name)
				rep.Skills = append(rep.Skills, drySkillResults(d, e)...)
			}
		} else {
			err := func() error {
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
			}()
			if err != nil {
				return err
			}
		}
	}
	return b.placeSkills(ctx, set, o, rep)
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
	switch k {
	case SkillOwn:
		return "the own copy changed"
	case SkillSet:
		return "the set copy changed"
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
	case kind == SkillOwn || kind == SkillLocal || kind == SkillSet:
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

// userSkillWants gives one want for each skill of a tool of yours or a
// product layer that has a store copy.
func (b *Bed) userSkillWants(set Set) []harness.SkillWant {
	store := b.SkillStore()
	var out []harness.SkillWant
	for _, d := range set.Tools() {
		if d.Spec.Skills == nil {
			continue
		}
		if !slices.Contains(d.Layers, LayerYours) && !slices.Contains(d.Layers, LayerInclude) &&
			!slices.Contains(d.Layers, LayerProduct) {
			continue
		}
		spec := d.Spec.Skills
		e, _ := b.lock.Entry(d.Name)
		variantVals := map[string]bool{}
		for _, v := range spec.For {
			variantVals[v] = true
		}
		for _, name := range slices.Sorted(maps.Keys(e.Skills)) {
			if variantVals[name] || !store.Has(name) {
				continue
			}
			w := harness.SkillWant{Name: name, Tool: d.Name, Target: b.userSkillTarget(d, *spec, name), Harnesses: spec.Harnesses}
			for _, h := range slices.Sorted(maps.Keys(spec.For)) {
				val := spec.For[h]
				base, _, _ := strings.Cut(val, "@")
				if base != name || !store.Has(val) {
					continue
				}
				if w.Variants == nil {
					w.Variants = map[harness.ID]string{}
				}
				w.Variants[h] = store.Path(val)
			}
			out = append(out, w)
		}
	}
	return out
}

// userSkillTarget gives the link target of one skill. A product layer local
// skill links to its own folder, so an existing product link is adopted.
func (b *Bed) userSkillTarget(d Declared, spec SkillSpec, name string) string {
	if slices.Contains(d.Layers, LayerProduct) && spec.Kind() == SkillLocal {
		if dir, ok := b.localSkillTarget(spec, d.Base, name); ok {
			return dir
		}
	}
	return b.SkillStore().Path(name)
}

// localSkillTarget gives the folder of one skill of a local source.
func (b *Bed) localSkillTarget(spec SkillSpec, base, name string) (string, bool) {
	dir, ok := spec.From.Local(b.env.Home, base)
	if !ok {
		return "", false
	}
	if _, err := os.Stat(filepath.Join(dir, "SKILL.md")); err == nil {
		return dir, true
	}
	sub := filepath.Join(dir, name)
	if _, err := os.Stat(filepath.Join(sub, "SKILL.md")); err == nil {
		return sub, true
	}
	return "", false
}

// projectSkillWants gives one want for each skill of the repository file
// that has a source to link. A local source links to its folder in the
// repository; another source uses the store copy.
func (b *Bed) projectSkillWants(decls []repoSkillDecl) []harness.SkillWant {
	store := b.SkillStore()
	byKey := map[string]*harness.SkillWant{}
	var order []string
	for _, d := range decls {
		key := d.Tool + "\x00" + d.Name
		if _, ok := byKey[key]; !ok {
			var target string
			if d.LocalDir != "" {
				target = d.LocalDir
			} else if store.Has(d.Name) {
				target = store.Path(d.Name)
			} else {
				continue
			}
			w := &harness.SkillWant{Name: d.Name, Tool: d.Tool, Target: target, Harnesses: d.Spec.Harnesses}
			if d.LocalDir == "" {
				for _, h := range slices.Sorted(maps.Keys(d.Spec.For)) {
					val := d.Spec.For[h]
					base, _, _ := strings.Cut(val, "@")
					if base == d.Name && store.Has(val) {
						if w.Variants == nil {
							w.Variants = map[harness.ID]string{}
						}
						w.Variants[h] = store.Path(val)
					}
				}
			}
			byKey[key] = w
			order = append(order, key)
		}
	}
	out := make([]harness.SkillWant, 0, len(order))
	for _, k := range order {
		out = append(out, *byKey[k])
	}
	return out
}

// skillPlacement collects the result of one placement run.
type skillPlacement struct {
	notes        []harness.SkillNote
	userLinks    []harness.SkillLink
	projectLinks []harness.SkillLink
	changed      map[string]string
	errs         []error
}

// placeSkills places the skill links of the user folders and of the
// repository of WorkDir.
func (b *Bed) placeSkills(ctx context.Context, set Set, o SyncOptions, rep *SyncReport) error {
	if o.DryRun || b.dryRun {
		return nil
	}
	placed, save, err := b.openPlaced(ctx, false)
	if err != nil {
		return err
	}
	finished := false
	defer func() {
		if !finished {
			_ = save() // release the lock
		}
	}()
	facts := b.Facts()
	installed := facts.InstalledIDs()
	if len(o.Harnesses) > 0 {
		installed = slices.DeleteFunc(installed, func(id harness.ID) bool {
			return !slices.Contains(o.Harnesses, id)
		})
	}
	placer := harness.NewPlacer(harness.PlacerOptions{Facts: facts, Placed: placed,
		Store: b.home.Skills(), Installed: installed})
	out := skillPlacement{changed: map[string]string{}}
	out.apply(ctx, placer, b.userSkillWants(set), harness.Scope{})
	if b.repo != nil && b.repoPath != "" {
		if err := b.placeProject(ctx, placer, placed, filepath.Dir(b.repoPath), &out); err != nil {
			return err
		}
	}
	if err := save(); err != nil {
		finished = true
		return err
	}
	finished = true
	reportSkillPlan(rep, out.userLinks, out.projectLinks, out.notes, out.changed, b)
	return errors.Join(out.errs...)
}

// apply plans and applies one scope.
func (p *skillPlacement) apply(ctx context.Context, placer *harness.Placer, wants []harness.SkillWant, scope harness.Scope) {
	plan := placer.Plan(wants, scope)
	added, err := placer.Apply(ctx, plan)
	if err != nil {
		p.errs = append(p.errs, err)
	}
	if scope.Project == "" {
		p.userLinks = append(p.userLinks, added...)
		p.userLinks = append(p.userLinks, plan.Keep...)
	} else {
		p.projectLinks = append(p.projectLinks, added...)
		p.projectLinks = append(p.projectLinks, plan.Keep...)
	}
	p.notes = append(p.notes, plan.Notes...)
	countChanged(p.changed, plan)
}

// placeProject places the skills of the repository file and excludes the
// links in its git exclude file.
func (b *Bed) placeProject(ctx context.Context, placer *harness.Placer, placed *harness.Placed, root string, out *skillPlacement) error {
	decls := b.repoSkillDecls(root, b.repo)
	wants, note, err := b.trustedProjectWants(ctx, root, decls)
	if err != nil {
		return err
	}
	if note != nil {
		out.notes = append(out.notes, *note)
	}
	out.apply(ctx, placer, wants, harness.Scope{Project: root})
	var names []string
	for _, ps := range placed.Skills {
		if samePath(ps.Project, root) && !slices.Contains(names, ps.Skill) {
			names = append(names, ps.Skill)
		}
	}
	if err := b.excludeSkills(root, names, placed); err != nil {
		out.errs = append(out.errs, err)
	}
	return nil
}

// trustedProjectWants asks once for the repository when a skill source is
// not trusted. A no or no terminal gives the note and no project wants.
func (b *Bed) trustedProjectWants(ctx context.Context, root string, decls []repoSkillDecl) ([]harness.SkillWant, *harness.SkillNote, error) {
	trust, err := LoadTrust(b.home.Trust())
	if err != nil {
		return nil, nil, err
	}
	if len(decls) == 0 || trustAllowsAll(trust, root, decls) {
		return b.projectSkillWants(decls), nil, nil
	}
	q := Question{Kind: AskTrustRepo, Subject: root,
		Text:   fmt.Sprintf("Trust the %d skills that %s asks for?", len(decls), b.tilde(root)),
		Detail: trustDetail(decls)}
	ok, askErr := b.confirm(ctx, q)
	if askErr != nil || !ok {
		text := fmt.Sprintf("this repository asks for %d skills. Run: %s trust", len(decls), b.name)
		return nil, &harness.SkillNote{Kind: harness.NoteNoCover, Path: root, Text: text}, nil
	}
	if err := b.saveTrustForRepo(root, decls); err != nil {
		return nil, nil, err
	}
	return b.projectSkillWants(decls), nil, nil
}

func trustAllowsAll(t *Trust, root string, decls []repoSkillDecl) bool {
	for _, d := range decls {
		if !t.Allows(root, d.Name, d.Source) {
			return false
		}
	}
	return true
}

// countChanged records the skills whose links the plan changes.
func countChanged(changed map[string]string, plan harness.SkillPlan) {
	for _, l := range plan.Add {
		changed[l.Skill] = l.Tool
	}
	for _, r := range plan.Remove {
		changed[r.Skill] = r.Tool
	}
}

// reportSkillPlan adds the links, notes, and events to the sync report.
func reportSkillPlan(rep *SyncReport, userLinks, projectLinks []harness.SkillLink, notes []harness.SkillNote, changed map[string]string, b *Bed) {
	all := append(append([]harness.SkillLink{}, userLinks...), projectLinks...)
	bySkill := map[string][]harness.SkillLink{}
	for _, l := range all {
		if !slices.ContainsFunc(bySkill[l.Skill], func(x harness.SkillLink) bool { return x.Link == l.Link }) {
			bySkill[l.Skill] = append(bySkill[l.Skill], l)
		}
	}
	for i := range rep.Skills {
		rep.Skills[i].Links = bySkill[rep.Skills[i].Skill]
	}
	for _, n := range notes {
		rep.SkillNotes = append(rep.SkillNotes, n)
		b.emit(Event{Kind: EventNote, Command: "sync", Part: PartSkills, Text: n.Text})
		for i := range rep.Skills {
			if n.Skill != "" && rep.Skills[i].Skill == n.Skill && !slices.Contains(rep.Skills[i].Notes, n.Text) {
				rep.Skills[i].Notes = append(rep.Skills[i].Notes, n.Text)
			}
		}
	}
	for _, skill := range slices.Sorted(maps.Keys(changed)) {
		b.emit(Event{Kind: EventSkillPlaced, Command: "sync", Tool: changed[skill], Part: PartSkills,
			Text: fmt.Sprintf("%s: links changed", skill)})
	}
}

// excludeSkills writes the marked block "toolbed skills" in the exclude
// file of the git folder of root. It gives one line for each project link.
func (b *Bed) excludeSkills(root string, names []string, placed *harness.Placed) error {
	root = absPathFor(root)
	exclude, ok, err := gitExcludePath(root)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	var lines []string
	for _, ps := range placed.Skills {
		if !samePath(ps.Project, root) {
			continue
		}
		if len(names) > 0 && !slices.Contains(names, ps.Skill) {
			continue
		}
		rel, err := filepath.Rel(root, ps.Link)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		lines = append(lines, "/"+filepath.ToSlash(rel))
	}
	slices.Sort(lines)
	lines = slices.Compact(lines)
	editor := fileedit.NewEditor(b.home.Backups(), b.env.Home, nil)
	blk := fileedit.Block{Name: "skills"}
	_, err = editor.Edit(exclude, func(c []byte) ([]byte, bool, error) {
		if len(lines) == 0 {
			out, changed := blk.Remove(c)
			return out, changed, nil
		}
		out, changed := blk.Apply(c, strings.Join(lines, "\n"))
		return out, changed, nil
	})
	if err != nil {
		return err
	}
	if len(lines) > 0 {
		placed.SetExclude(harness.PlacedExclude{Repo: root, File: exclude})
	} else {
		placed.DropExclude(root)
	}
	return nil
}

// gitExcludePath finds the info/exclude file of the git folder of root. A
// .git file names its gitdir and then its commondir.
func gitExcludePath(root string) (string, bool, error) {
	dotgit := filepath.Join(root, ".git")
	st, err := os.Stat(dotgit)
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("read %s: %w", dotgit, err)
	}
	if st.IsDir() {
		return filepath.Join(dotgit, "info", "exclude"), true, nil
	}
	data, err := os.ReadFile(dotgit)
	if err != nil {
		return "", false, fmt.Errorf("read %s: %w", dotgit, err)
	}
	dir := ""
	for _, line := range strings.Split(string(data), "\n") {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), "gitdir:"); ok {
			dir = strings.TrimSpace(rest)
			break
		}
	}
	if dir == "" {
		return "", false, nil
	}
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(root, dir)
	}
	dir = filepath.Clean(dir)
	common := dir
	if data, err := os.ReadFile(filepath.Join(dir, "commondir")); err == nil {
		c := strings.TrimSpace(string(data))
		if c != "" {
			if !filepath.IsAbs(c) {
				c = filepath.Join(dir, c)
			}
			common = filepath.Clean(c)
		}
	}
	return filepath.Join(common, "info", "exclude"), true, nil
}

func absPathFor(p string) string {
	if a, err := filepath.Abs(p); err == nil {
		return filepath.Clean(a)
	}
	return filepath.Clean(p)
}

func samePath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return absPathFor(a) == absPathFor(b)
}
