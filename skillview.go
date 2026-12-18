package toolbed

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/trebi-ai/agent-toolbed/harness"
)

// SkillStatus is the state of one skill on this machine.
type SkillStatus string

// The states of a skill.
const (
	SkillPlaced    SkillStatus = "placed"
	SkillPartial   SkillStatus = "partial"
	SkillNotPlaced SkillStatus = "not_placed"
	SkillMissing   SkillStatus = "missing"
	SkillMismatch  SkillStatus = "changed"
	SkillUntrusted SkillStatus = "untrusted"
	SkillClash     SkillStatus = "clash"
	SkillYours     SkillStatus = "yours"
)

// SkillListOptions limits SkillList.
type SkillListOptions struct {
	// Tools are tool names. Only the skills of these tools are listed.
	Tools []string
	// Harness limits the rows and the harness view to one harness.
	Harness harness.ID
	// Project adds the skills of the repository of WorkDir.
	Project bool
}

// SkillRow is one declared skill and its state on this machine.
type SkillRow struct {
	Name      string                `json:"name"`
	Tool      string                `json:"tool"`
	Layer     LayerName             `json:"layer"`
	Kind      SkillKind             `json:"kind"`
	Source    string                `json:"source"`
	Path      string                `json:"path,omitempty"`
	Hash      string                `json:"hash,omitempty"`
	Locked    string                `json:"locked,omitempty"`
	Version   string                `json:"version,omitempty"`
	Pointer   bool                  `json:"pointer,omitempty"`
	Harnesses []harness.ID          `json:"harnesses"`
	Placed    map[harness.ID]bool   `json:"placed"`
	Links     []harness.SkillLink   `json:"links,omitempty"`
	Variants  map[harness.ID]string `json:"variants,omitempty"`
	Project   string                `json:"project,omitempty"`
	Status    SkillStatus           `json:"status"`
	Notes     []string              `json:"notes,omitempty"`
}

// SkillSeen is one entry with a skill name in a harness folder.
type SkillSeen struct {
	Path  string `json:"path"`
	Yours bool   `json:"yours,omitempty"`
}

// WhichSkill is the row of a skill and the entries that the harnesses see.
type WhichSkill struct {
	SkillRow
	Seen map[harness.ID][]SkillSeen `json:"seen"`
}

// FileChange names the kind of a file change in SkillFileDiff.
type FileChange string

// The kinds of file change.
const (
	FileAdded   FileChange = "added"
	FileRemoved FileChange = "removed"
	FileChanged FileChange = "changed"
	FileMode    FileChange = "mode"
)

// SkillFileDiff is one file change between the store copy and a fresh copy.
type SkillFileDiff struct {
	Path   string     `json:"path"`
	Change FileChange `json:"change"`
	Binary bool       `json:"binary,omitempty"`
	Before []byte     `json:"-"`
	After  []byte     `json:"-"`
}

// SkillDiff is the comparison of one skill with a fresh copy.
type SkillDiff struct {
	Tool    string          `json:"tool"`
	Skill   string          `json:"skill"`
	Locked  string          `json:"locked,omitempty"`
	Fresh   string          `json:"fresh"`
	Commit  string          `json:"commit,omitempty"`
	NoLocal bool            `json:"no_local,omitempty"`
	Files   []SkillFileDiff `json:"files"`
}

// skillDeclInfo is one declaration with the names of its skills.
type skillDeclInfo struct {
	decl      Declared
	spec      *SkillSpec
	names     []string
	localDirs map[string]string
}

// skillView holds the files that the skill checks share.
type skillView struct {
	b         *Bed
	facts     harness.Facts
	installed []harness.ID
	placed    *harness.Placed
	trust     *Trust
	st        *machineState
	store     SkillStore
	repoRoot  string
}

func (b *Bed) newSkillView() (*skillView, error) {
	facts := b.Facts()
	placed, err := harness.LoadPlaced(b.home.Placed())
	if err != nil {
		return nil, err
	}
	trust, err := LoadTrust(b.home.Trust())
	if err != nil {
		return nil, err
	}
	st, err := loadMachine(b.home.Machine())
	if err != nil {
		return nil, err
	}
	root := ""
	if b.repoPath != "" {
		root = filepath.Dir(b.repoPath)
	}
	return &skillView{b: b, facts: facts, installed: facts.InstalledIDs(), placed: placed,
		trust: trust, st: st, store: b.SkillStore(), repoRoot: root}, nil
}

// SkillList gives one row for each declared skill, sorted by name.
func (b *Bed) SkillList(ctx context.Context, o SkillListOptions) ([]SkillRow, error) {
	_ = ctx
	v, err := b.newSkillView()
	if err != nil {
		return nil, err
	}
	set := b.skillSet(o.Project)
	return v.rows(set, set, o)
}

// SkillsFor gives the skill rows of the named tools from all layers.
func (b *Bed) SkillsFor(ctx context.Context, tools []string) ([]SkillRow, error) {
	_ = ctx
	set := b.skillSet(true)
	for _, name := range tools {
		if _, ok := set.Lookup(name); !ok {
			return nil, fmt.Errorf("%w: %s", ErrNotFound, name)
		}
	}
	v, err := b.newSkillView()
	if err != nil {
		return nil, err
	}
	return v.rows(set, set, SkillListOptions{Tools: tools, Project: true})
}

// WhichSkill gives the row of a skill and each entry that a harness sees.
func (b *Bed) WhichSkill(ctx context.Context, name string) (WhichSkill, error) {
	_ = ctx
	v, err := b.newSkillView()
	if err != nil {
		return WhichSkill{}, err
	}
	set := b.skillSet(true)
	rows, err := v.rows(set, set, SkillListOptions{Project: true})
	if err != nil {
		return WhichSkill{}, err
	}
	var row SkillRow
	found := false
	for _, r := range rows {
		if r.Name == name {
			row, found = r, true
			break
		}
	}
	seen := map[harness.ID][]SkillSeen{}
	for _, id := range v.installed {
		folders := v.facts.SkillFolders()
		if v.repoRoot != "" {
			folders = append(folders, v.facts.ProjectSkillFolders(v.repoRoot)...)
		}
		paths := map[string]bool{}
		for _, folder := range folders {
			if !folder.Reads(id) {
				continue
			}
			p := filepath.Join(folder.Path, name)
			if !exists(p) || paths[p] {
				continue
			}
			paths[p] = true
			seen[id] = append(seen[id], SkillSeen{Path: p, Yours: !v.owned(p)})
		}
		slices.SortFunc(seen[id], func(a, b SkillSeen) int { return strings.Compare(a.Path, b.Path) })
		if len(seen[id]) == 0 {
			delete(seen, id)
		}
	}
	if !found && len(seen) == 0 {
		return WhichSkill{}, fmt.Errorf("%w: skill %s", ErrNotFound, name)
	}
	if !found {
		row = SkillRow{Name: name, Harnesses: []harness.ID{}, Placed: map[harness.ID]bool{}, Status: SkillNotPlaced}
	}
	return WhichSkill{SkillRow: row, Seen: seen}, nil
}

// SkillDiff compares each skill of a tool with a fresh copy.
func (b *Bed) SkillDiff(ctx context.Context, tool string) ([]SkillDiff, error) {
	set := b.skillSet(true)
	d, ok := set.Lookup(tool)
	if !ok || d.Spec.Skills == nil {
		return nil, fmt.Errorf("%w: %s has skills not declared", ErrNotFound, tool)
	}
	e, _ := b.lock.Entry(tool)
	freshEntry := e
	freshEntry.Skills = nil
	fetched, cleanup, err := b.fetchSkills(ctx, d, freshEntry)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	slices.SortFunc(fetched, func(a, b fetchedSkill) int { return strings.Compare(a.name, b.name) })
	out := make([]SkillDiff, 0, len(fetched))
	for _, f := range fetched {
		old := e.Skills[f.name]
		noLocal := !b.SkillStore().Has(f.name)
		files, err := diffSkillTrees(b.SkillStore().Path(f.name), f.dir, noLocal)
		if err != nil {
			return nil, err
		}
		out = append(out, SkillDiff{Tool: tool, Skill: f.name, Locked: old.SHA256,
			Fresh: f.hash, Commit: f.commit, NoLocal: noLocal, Files: files})
	}
	return out, nil
}

// checkSkills reports the state of the skills and the links of this
// machine. It runs no command.
func (b *Bed) checkSkills(ctx context.Context) ([]Finding, error) {
	_ = ctx
	v, err := b.newSkillView()
	if err != nil {
		return nil, err
	}
	set := b.skillSet(true)
	rows, err := v.rows(set, set, SkillListOptions{Project: true})
	if err != nil {
		return nil, err
	}
	out := v.skillFindings(set, rows)
	if len(out) == 0 {
		out = append(out, Finding{Level: LevelOK, Text: fmt.Sprintf("%d skills placed", len(rows))})
	}
	return out, nil
}

// skillFindings builds the skill findings of Doctor.
func (v *skillView) skillFindings(set Set, rows []SkillRow) []Finding {
	b := v.b
	var out []Finding
	fixSync := func(tools ...string) func(context.Context) error {
		return func(ctx context.Context) error {
			_, err := b.Sync(ctx, SyncOptions{Tools: tools, Parts: []Part{PartSkills}})
			return err
		}
	}
	fixPlace := fixSync()
	seenMissing := map[string]bool{}
	for _, row := range rows {
		if v.store.Has(row.Name) || seenMissing[row.Name] {
			continue
		}
		seenMissing[row.Name] = true
		f := Finding{Subject: row.Name, Level: LevelProblem,
			Text: "no store copy in " + b.tilde(v.store.Path(row.Name)),
			Fix:  b.name + " sync"}
		out = append(out, f.WithFix(fixSync(row.Tool)))
	}
	for _, ps := range v.placed.Skills {
		if exists(ps.Link) {
			if _, err := os.Stat(ps.Link); err == nil {
				continue
			}
		}
		text := "owned skill link is gone: " + b.tilde(ps.Link)
		if exists(ps.Link) {
			text = "owned skill link is broken: " + b.tilde(ps.Link)
		}
		f := Finding{Subject: b.tilde(ps.Link), Level: LevelProblem, Text: text, Fix: b.name + " sync"}
		out = append(out, f.WithFix(fixPlace))
	}
	out = append(out, v.clashFindings(rows)...)
	out = append(out, v.freshFindings(rows)...)
	out = append(out, v.userFindings(rows)...)
	out = append(out, v.coverFindings(rows)...)
	out = append(out, v.repoFindings()...)
	out = append(out, v.orphanFindings(set)...)
	return out
}

func (v *skillView) clashFindings(rows []SkillRow) []Finding {
	tools := map[string][]string{}
	for _, row := range rows {
		if row.Status == SkillClash && !slices.Contains(tools[row.Name], row.Tool) {
			tools[row.Name] = append(tools[row.Name], row.Tool)
		}
	}
	var out []Finding
	for _, name := range slices.Sorted(maps.Keys(tools)) {
		ts := slices.Sorted(slices.Values(tools[name]))
		out = append(out, Finding{Subject: name, Level: LevelProblem,
			Text: "two tools give this skill: " + strings.Join(ts, ", ")})
	}
	return out
}

func (v *skillView) freshFindings(rows []SkillRow) []Finding {
	b := v.b
	seen := map[string]bool{}
	var out []Finding
	for _, row := range rows {
		if row.Locked == "" || seen[row.Name+"\x00"+row.Tool] {
			continue
		}
		fresh := v.st.Skills[row.Name].Fresh
		if fresh == "" || fresh == row.Locked {
			continue
		}
		seen[row.Name+"\x00"+row.Tool] = true
		out = append(out, Finding{Subject: row.Name, Level: LevelNote,
			Text: fmt.Sprintf("%s: the fresh hash %s differs from the lock %s", row.Tool, fresh, row.Locked),
			Fix:  fmt.Sprintf("%s diff %s --skill, then %s pin %s", b.name, row.Tool, b.name, row.Tool)})
	}
	return out
}

func (v *skillView) userFindings(rows []SkillRow) []Finding {
	seen := map[string]bool{}
	var out []Finding
	for _, row := range rows {
		for _, id := range v.installed {
			folders := v.facts.SkillFolders()
			for _, folder := range folders {
				if !folder.Reads(id) {
					continue
				}
				p := filepath.Join(folder.Path, row.Name)
				key := string(id) + "\x00" + p
				if !exists(p) || v.owned(p) || seen[key] {
					continue
				}
				seen[key] = true
				out = append(out, Finding{Subject: row.Name, Level: LevelNote,
					Text: fmt.Sprintf("%s: yours in %s", v.b.tilde(p), id)})
			}
		}
	}
	return out
}

func (v *skillView) coverFindings(rows []SkillRow) []Finding {
	var out []Finding
	seen := map[string]bool{}
	for _, row := range rows {
		key := row.Tool + "\x00" + row.Name + "\x00" + row.Project
		if seen[key] {
			continue
		}
		seen[key] = true
		scope := harness.Scope{Project: row.Project}
		cov := v.facts.Cover(row.Harnesses, scope)
		for _, id := range cov.Twice {
			out = append(out, Finding{Subject: row.Name, Level: LevelNote,
				Text: fmt.Sprintf("%s sees %s two times", id, row.Name)})
		}
		for _, id := range cov.Missing {
			out = append(out, Finding{Subject: row.Name, Level: LevelNote,
				Text: fmt.Sprintf("%s has no skill folder for %s", id, row.Name)})
		}
		folders := v.facts.SkillFolders()
		if row.Project != "" {
			folders = append(folders, v.facts.ProjectSkillFolders(row.Project)...)
		}
		for _, id := range v.installed {
			n := 0
			paths := map[string]bool{}
			for _, folder := range folders {
				if !folder.Reads(id) {
					continue
				}
				p := filepath.Join(folder.Path, row.Name)
				if exists(p) && !paths[p] {
					paths[p] = true
					n++
				}
			}
			if n > 1 {
				out = append(out, Finding{Subject: row.Name, Level: LevelNote,
					Text: fmt.Sprintf("%s sees %s in %d folders", id, row.Name, n)})
			}
		}
	}
	return out
}

func (v *skillView) repoFindings() []Finding {
	if v.b.repo == nil || v.repoRoot == "" {
		return nil
	}
	decls := v.b.repoSkillDecls(v.repoRoot, v.b.repo)
	if len(decls) == 0 || trustAllowsAll(v.trust, v.repoRoot, decls) {
		return nil
	}
	n := 0
	for _, d := range decls {
		if !v.trust.Allows(v.repoRoot, d.Name, d.Source) {
			n++
		}
	}
	return []Finding{{Subject: v.repoRoot, Level: LevelNote,
		Text: fmt.Sprintf("the repository asks for %d skill(s) that are not trusted", n),
		Fix:  v.b.name + " trust " + v.b.tilde(v.repoRoot)}}
}

func (v *skillView) orphanFindings(set Set) []Finding { //nolint:gocyclo // one branch per skill source kind
	b := v.b
	declared := map[string]map[string]bool{}
	for _, d := range set.Tools() {
		if d.Spec.Skills == nil {
			continue
		}
		names := map[string]bool{}
		declared[d.Name] = names
		spec := d.Spec.Skills
		switch spec.Kind() {
		case SkillLocal:
			dir, ok := spec.From.Local(b.env.Home, d.Base)
			if ok {
				if skills, err := scanSkillDir(dir, filepath.Base(dir), ""); err == nil {
					for _, f := range skills {
						names[f.name] = true
					}
				}
			}
		case SkillOwn:
			names[d.Name] = true
			if storeNames, err := b.SkillStore().Names(); err == nil {
				for _, n := range storeNames {
					if n == d.Name || strings.HasPrefix(n, d.Name+"@") {
						names[n] = true
					}
				}
			}
		default:
			e, _ := b.lock.Entry(d.Name)
			for _, n := range slices.Sorted(maps.Keys(e.Skills)) {
				names[n] = true
			}
			names[defaultSkillName(d.Name, *spec)] = true
		}
		for _, val := range spec.For {
			names[val] = true
		}
	}
	var out []Finding
	for _, tool := range slices.Sorted(maps.Keys(b.lock.Tools)) {
		e := b.lock.Tools[tool]
		for _, skill := range slices.Sorted(maps.Keys(e.Skills)) {
			if declared[tool][skill] {
				continue
			}
			f := Finding{Subject: skill, Level: LevelNote,
				Text: fmt.Sprintf("%s: the lock has this skill, but no entry declares it", tool),
				Fix:  fmt.Sprintf("drop %s from the lock", skill)}
			out = append(out, f.WithFix(func(ctx context.Context) error {
				return b.dropLockSkill(ctx, tool, skill)
			}))
		}
	}
	return out
}

// dropLockSkill removes one orphan skill from a lock entry.
func (b *Bed) dropLockSkill(ctx context.Context, tool, skill string) error {
	unlock, err := b.beginWrite(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	e, ok := b.lock.Entry(tool)
	if !ok || len(e.Skills) == 0 {
		return nil
	}
	e.Skills = maps.Clone(e.Skills)
	delete(e.Skills, skill)
	if e.Version == "" && len(e.Skills) == 0 {
		b.lock.Delete(tool)
	} else {
		b.lock.Set(tool, e)
	}
	return b.lock.Save()
}

// skillSet gives the layers that the skill view reads.
func (b *Bed) skillSet(project bool) Set {
	var layers []Layer
	for _, l := range b.allLayers() {
		if l.Name == LayerRepo && !project {
			continue
		}
		layers = append(layers, l)
	}
	return Merge(layers...)
}

// rows builds the rows of set. clashSet is the set for clash detection.
func (v *skillView) rows(set, clashSet Set, o SkillListOptions) ([]SkillRow, error) {
	infos, err := v.decls(set)
	if err != nil {
		return nil, err
	}
	clash := map[string]bool{}
	byName := map[string][]string{}
	clashInfos, err := v.decls(clashSet)
	if err != nil {
		return nil, err
	}
	for _, info := range clashInfos {
		for _, name := range info.names {
			byName[name] = append(byName[name], info.decl.Name)
		}
	}
	for name, tools := range byName {
		slices.Sort(tools)
		tools = slices.Compact(tools)
		if len(tools) > 1 {
			clash[name] = true
		}
	}
	var out []SkillRow
	for _, info := range infos {
		if len(o.Tools) > 0 && !slices.Contains(o.Tools, info.decl.Name) {
			continue
		}
		for _, name := range info.names {
			row, err := v.row(info, name, clash[name], o)
			if err != nil {
				return nil, err
			}
			if o.Harness != "" && len(row.Harnesses) == 0 {
				continue
			}
			out = append(out, row)
		}
	}
	slices.SortStableFunc(out, func(a, b SkillRow) int {
		if c := strings.Compare(a.Name, b.Name); c != 0 {
			return c
		}
		return strings.Compare(a.Tool, b.Tool)
	})
	return out, nil
}

// decls reads the skill names of each declaration in set.
func (v *skillView) decls(set Set) ([]skillDeclInfo, error) {
	var out []skillDeclInfo
	for _, d := range set.Tools() {
		if d.Spec.Skills == nil {
			continue
		}
		e, _ := v.b.lock.Entry(d.Name)
		info := skillDeclInfo{decl: d, spec: d.Spec.Skills, localDirs: map[string]string{}}
		if v.isRepoLocal(d) {
			info.names, info.localDirs = v.repoLocalNames(d)
		}
		if len(info.names) == 0 {
			info.names = declaredSkillNames(d, e)
		}
		out = append(out, info)
	}
	return out, nil
}

// declaredSkillNames gives the base skill names of a declaration from the
// lock, else from its source.
func declaredSkillNames(d Declared, e LockEntry) []string {
	variants := map[string]bool{}
	for _, val := range d.Spec.Skills.For {
		variants[val] = true
	}
	var names []string
	for _, n := range slices.Sorted(maps.Keys(e.Skills)) {
		if !variants[n] {
			names = append(names, n)
		}
	}
	if len(names) == 0 {
		names = []string{defaultSkillName(d.Name, *d.Spec.Skills)}
	}
	return names
}

// isRepoLocal is true for a local source of a repository file.
func (v *skillView) isRepoLocal(d Declared) bool {
	if d.Spec.Skills == nil || d.Spec.Skills.Kind() != SkillLocal {
		return false
	}
	return slices.Contains(d.Layers, LayerRepo) && v.repoRoot != "" && samePath(d.Base, v.repoRoot)
}

// repoLocalNames scans a repository local skill folder.
func (v *skillView) repoLocalNames(d Declared) ([]string, map[string]string) {
	dir, ok := d.Spec.Skills.From.Local(v.b.env.Home, d.Base)
	if !ok {
		return []string{defaultSkillName(d.Name, *d.Spec.Skills)}, nil
	}
	skills, err := scanSkillDir(dir, filepath.Base(dir), "")
	if err != nil {
		return []string{defaultSkillName(d.Name, *d.Spec.Skills)}, map[string]string{defaultSkillName(d.Name, *d.Spec.Skills): dir}
	}
	names := make([]string, 0, len(skills))
	dirs := make(map[string]string, len(skills))
	for _, s := range skills {
		names = append(names, s.name)
		dirs[s.name] = s.dir
	}
	slices.Sort(names)
	return names, dirs
}

// row builds one row of a declared skill.
func (v *skillView) row(info skillDeclInfo, name string, clash bool, o SkillListOptions) (SkillRow, error) {
	d, spec := info.decl, info.spec
	e, _ := v.b.lock.Entry(d.Name)
	old := e.Skills[name]
	path := v.store.Path(name)
	if v.isRepoLocal(d) {
		if dir, ok := info.localDirs[name]; ok {
			path = dir
		}
	}
	hash := ""
	if pathExists(path) {
		h, err := SkillHash(os.DirFS(path))
		if err != nil {
			return SkillRow{}, err
		}
		hash = h
	}
	project := ""
	if slices.Contains(d.Layers, LayerRepo) && v.repoRoot != "" {
		project = v.repoRoot
	}
	targets := v.targets(spec, o.Harness)
	links, placed := v.linksFor(d.Name, name, project)
	placedMap := map[harness.ID]bool{}
	for _, id := range targets {
		placedMap[id] = placed[id]
	}
	user := v.userHarnesses(name, targets)
	variants := map[harness.ID]string{}
	for h, val := range spec.For {
		variants[h] = v.store.Path(val)
	}
	row := SkillRow{
		Name: name, Tool: d.Name, Layer: d.Layer, Kind: spec.Kind(),
		Source: sourceText(*spec, old), Path: path, Hash: hash, Locked: old.SHA256,
		Version: e.Version, Pointer: isPointer(*spec),
		Harnesses: targets, Placed: placedMap, Links: links, Variants: variants,
		Project: project,
	}
	if len(variants) == 0 {
		row.Variants = nil
	}
	row.Status = v.status(row, info, clash, user)
	return row, nil
}

// status gives the state of one row in the fixed check order.
func (v *skillView) status(row SkillRow, info skillDeclInfo, clash bool, user map[harness.ID]bool) SkillStatus { //nolint:gocyclo // one branch per status rule
	lock := row.Locked
	changed := lock != "" && ((v.st.Skills[row.Name].Fresh != "" && v.st.Skills[row.Name].Fresh != lock) ||
		(row.Hash != "" && row.Hash != lock))
	untrusted := false
	if slices.Contains(info.decl.Layers, LayerRepo) && v.repoRoot != "" {
		untrusted = !v.trust.Allows(v.repoRoot, row.Name, trustSource(*info.spec))
	}
	placed := 0
	for _, on := range row.Placed {
		if on {
			placed++
		}
	}
	switch {
	case !v.store.Has(row.Name):
		return SkillMissing
	case clash:
		return SkillClash
	case untrusted:
		return SkillUntrusted
	case changed:
		return SkillMismatch
	case len(user) > 0:
		return SkillYours
	case placed > 0 && placed < len(row.Harnesses):
		return SkillPartial
	case len(row.Harnesses) > 0 && placed == len(row.Harnesses):
		return SkillPlaced
	}
	return SkillNotPlaced
}

// targets gives the installed harnesses of a declaration.
func (v *skillView) targets(spec *SkillSpec, only harness.ID) []harness.ID {
	out := []harness.ID{}
	for _, id := range v.installed {
		if len(spec.Harnesses) > 0 {
			if !slices.Contains(spec.Harnesses, id) {
				continue
			}
		} else if !v.facts.HasSkillFolder(id) {
			continue
		}
		if only != "" && id != only {
			continue
		}
		out = append(out, id)
	}
	return out
}

// linksFor gives the existing owned links and the covered harnesses of one
// skill.
func (v *skillView) linksFor(tool, name, project string) ([]harness.SkillLink, map[harness.ID]bool) {
	placed := map[harness.ID]bool{}
	var links []harness.SkillLink
	for _, ps := range v.placed.Skills {
		if ps.Tool != tool || ps.Skill != name {
			continue
		}
		if project == "" {
			if ps.Project != "" {
				continue
			}
		} else if !samePath(ps.Project, project) {
			continue
		}
		if !exists(ps.Link) {
			continue
		}
		hs := v.linkHarnesses(ps)
		links = append(links, harness.SkillLink{Link: ps.Link, Target: ps.Target, Tool: ps.Tool,
			Skill: ps.Skill, Harnesses: hs, Project: ps.Project})
		for _, id := range hs {
			placed[id] = true
		}
	}
	return links, placed
}

// linkHarnesses gives the installed harnesses that read the link of ps.
func (v *skillView) linkHarnesses(ps harness.PlacedSkill) []harness.ID {
	dir := filepath.Dir(ps.Link)
	folders := v.facts.SkillFolders()
	if ps.Project != "" {
		folders = append(folders, v.facts.ProjectSkillFolders(ps.Project)...)
	}
	var out []harness.ID
	for _, folder := range folders {
		if !samePath(folder.Path, dir) {
			continue
		}
		for _, id := range folder.Readers {
			if (len(v.installed) == 0 || slices.Contains(v.installed, id)) && !slices.Contains(out, id) {
				out = append(out, id)
			}
		}
	}
	slices.SortFunc(out, func(a, b harness.ID) int { return slices.Index(harness.IDs(), a) - slices.Index(harness.IDs(), b) })
	return out
}

// userHarnesses gives the target harnesses that keep a user entry with name.
func (v *skillView) userHarnesses(name string, targets []harness.ID) map[harness.ID]bool {
	out := map[harness.ID]bool{}
	folders := v.facts.SkillFolders()
	for _, folder := range folders {
		if folder.VendorOnly {
			continue
		}
		p := filepath.Join(folder.Path, name)
		if !exists(p) || v.owned(p) {
			continue
		}
		for _, id := range folder.Readers {
			if slices.Contains(targets, id) {
				out[id] = true
			}
		}
	}
	return out
}

// owned is true when a path is a link that toolbed owns.
func (v *skillView) owned(p string) bool {
	if _, ok := v.placed.Skill(p); ok {
		return true
	}
	return v.placed.OwnsLink(p, v.b.home.Skills())
}

func pathExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

func isPointer(s SkillSpec) bool {
	return s.Kind() == SkillCommand && slices.Contains(s.Command, "--setup")
}

// sourceText gives the short source text of a skill spec.
func sourceText(s SkillSpec, old LockSkill) string {
	var text string
	switch s.Kind() {
	case SkillCommand:
		var parts []string
		for _, a := range s.Command {
			if a == "{dir}" {
				continue
			}
			parts = append(parts, a)
		}
		text = strings.Join(parts, " ")
	case SkillGitHub:
		commit := old.Commit
		if len(commit) > 7 {
			commit = commit[:7]
		}
		if commit != "" {
			text = "github " + commit
		} else {
			text = string(s.From)
		}
	case SkillOwn:
		text = "own"
	default:
		text = string(s.From)
	}
	for _, h := range slices.Sorted(maps.Keys(s.For)) {
		_, variant, ok := strings.Cut(s.For[h], "@")
		if !ok {
			variant = s.For[h]
		}
		text += fmt.Sprintf(", %s: @%s", h, variant)
	}
	return text
}

// diffSkillTrees gives the file changes from oldDir to newDir.
func diffSkillTrees(oldDir, newDir string, noLocal bool) ([]SkillFileDiff, error) {
	oldFiles, err := readSkillTree(oldDir, noLocal)
	if err != nil {
		return nil, err
	}
	newFiles, err := readSkillTree(newDir, false)
	if err != nil {
		return nil, err
	}
	all := map[string]bool{}
	for p := range oldFiles {
		all[p] = true
	}
	for p := range newFiles {
		all[p] = true
	}
	paths := slices.Sorted(maps.Keys(all))
	out := []SkillFileDiff{}
	for _, p := range paths {
		old, oldOK := oldFiles[p]
		fresh, newOK := newFiles[p]
		switch {
		case !oldOK:
			binary := isBinary(fresh.data)
			f := SkillFileDiff{Path: p, Change: FileAdded, Binary: binary}
			if !binary {
				f.After = fresh.data
			}
			out = append(out, f)
		case !newOK:
			binary := isBinary(old.data)
			f := SkillFileDiff{Path: p, Change: FileRemoved, Binary: binary}
			if !binary {
				f.Before = old.data
			}
			out = append(out, f)
		case !bytes.Equal(old.data, fresh.data):
			binary := isBinary(old.data) || isBinary(fresh.data)
			f := SkillFileDiff{Path: p, Change: FileChanged, Binary: binary}
			if !binary {
				f.Before, f.After = old.data, fresh.data
			}
			out = append(out, f)
		case old.exec != fresh.exec:
			out = append(out, SkillFileDiff{Path: p, Change: FileMode})
		}
	}
	return out, nil
}

type skillFileData struct {
	data []byte
	exec bool
}

// readSkillTree reads each regular file below root.
func readSkillTree(root string, missingOK bool) (map[string]skillFileData, error) {
	out := map[string]skillFileData{}
	if _, err := os.Stat(root); errors.Is(err, fs.ErrNotExist) && missingOK {
		return out, nil
	}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" && p != root {
				return fs.SkipDir
			}
			return nil
		}
		if d.Name() == ".DS_Store" {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		out[filepath.ToSlash(rel)] = skillFileData{data: data, exec: fi.Mode().Perm()&0o111 != 0}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func isBinary(data []byte) bool {
	return bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data)
}
