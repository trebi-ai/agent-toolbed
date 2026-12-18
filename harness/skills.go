package harness

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Scope is the place where skills go: the user folders when Project is
// empty, else the project folders below Project.
type Scope struct {
	Project string
}

// Cover is the smallest set of skill folders that covers the harnesses of
// want. Twice lists harnesses that see a skill two times. Missing lists
// harnesses that have no allowed folder.
type Cover struct {
	Folders []SkillFolder
	Twice   []ID
	Missing []ID
}

// SkillWant is one skill to place. Name is the skill name. Target is the
// folder of the copy. Variants maps a harness to the folder of its variant
// copy.
type SkillWant struct {
	Name      string
	Tool      string
	Target    string
	Harnesses []ID
	Variants  map[ID]string
}

// SkillLink is one skill link that toolbed places.
type SkillLink struct {
	Link      string `json:"link"`
	Target    string `json:"target"`
	Tool      string `json:"tool"`
	Skill     string `json:"skill"`
	Harnesses []ID   `json:"harnesses"`
	Project   string `json:"project,omitempty"`
}

// SkillNoteKind names the kind of a skill note.
type SkillNoteKind string

// The kinds of skill note.
const (
	NoteYours   SkillNoteKind = "yours"
	NoteTwice   SkillNoteKind = "twice"
	NoteNoCover SkillNoteKind = "no_cover"
	NoteEdited  SkillNoteKind = "edited"
)

// SkillNote is one note about a skill placement.
type SkillNote struct {
	Kind      SkillNoteKind `json:"kind"`
	Skill     string        `json:"skill"`
	Path      string        `json:"path,omitempty"`
	Harnesses []ID          `json:"harnesses,omitempty"`
	Text      string        `json:"text"`
}

// SkillPlan is the plan of one placement.
type SkillPlan struct {
	Add    []SkillLink
	Keep   []SkillLink
	Remove []PlacedSkill
	Notes  []SkillNote
}

// PlacerOptions configures a Placer.
type PlacerOptions struct {
	Facts     Facts
	Placed    *Placed
	Store     string
	Installed []ID
	DryRun    bool
}

// Placer plans and applies the skill links of the harnesses.
type Placer struct {
	facts     Facts
	placed    *Placed
	store     string
	installed []ID
	dryRun    bool
}

// LinkError is one link that failed.
type LinkError struct {
	Link string
	Err  error
}

func (e *LinkError) Error() string { return fmt.Sprintf("link %s: %v", e.Link, e.Err) }
func (e *LinkError) Unwrap() error { return e.Err }

var errNoLink = errors.New("harness: links are not available on this file system")

// NewPlacer makes a Placer. An empty Installed is Facts.InstalledIDs.
func NewPlacer(o PlacerOptions) *Placer {
	installed := slices.Clone(o.Installed)
	if len(installed) == 0 {
		installed = o.Facts.InstalledIDs()
	}
	placed := o.Placed
	if placed == nil {
		placed = &Placed{Version: 1, Skills: []PlacedSkill{}, MCP: []PlacedMCP{}}
	}
	return &Placer{facts: o.Facts, placed: placed, store: absPath(o.Store), installed: installed, dryRun: o.DryRun}
}

// Cover gives the smallest set of folders that lets each harness of want
// see a skill one time. It prefers no overlap, then fewest folders, then
// the folder order of Facts.
func (f Facts) Cover(want []ID, s Scope) Cover {
	cands := f.coverCandidates(want, s)
	missing := f.coverMissing(want, cands)
	allowed := map[ID]bool{}
	for _, id := range want {
		allowed[id] = !slices.Contains(missing, id)
	}
	var best []int
	bestOverlap := 0
	found := false
	for mask := 0; mask < 1<<len(cands); mask++ {
		sel := maskIndices(mask, len(cands))
		overlap, ok := f.coverScore(want, cands, sel, allowed)
		if !ok {
			continue
		}
		if !found || overlap < bestOverlap || (overlap == bestOverlap && betterSubset(sel, best)) {
			best, bestOverlap, found = sel, overlap, true
		}
	}
	return f.buildCover(cands, want, best, missing, allowed)
}

// coverCandidates gives the folders that the installed readers of want may use.
func (f Facts) coverCandidates(want []ID, s Scope) []SkillFolder {
	installed := map[ID]bool{}
	for _, id := range f.InstalledIDs() {
		installed[id] = true
	}
	var all []SkillFolder
	if s.Project == "" {
		all = f.SkillFolders()
	} else {
		all = f.ProjectSkillFolders(s.Project)
	}
	var cands []SkillFolder
	for _, folder := range all {
		if folder.VendorOnly || !folderAllowed(folder, installed, want) {
			continue
		}
		cands = append(cands, folder)
	}
	return cands
}

func folderAllowed(folder SkillFolder, installed map[ID]bool, want []ID) bool {
	hasReader := false
	for _, r := range folder.Readers {
		if !installed[r] {
			continue
		}
		hasReader = true
		if !slices.Contains(want, r) {
			return false
		}
	}
	return hasReader
}

// coverMissing gives the harnesses of want with no allowed folder.
func (f Facts) coverMissing(want []ID, cands []SkillFolder) []ID {
	var missing []ID
	for _, id := range want {
		ok := false
		for _, folder := range cands {
			if folder.Reads(id) {
				ok = true
				break
			}
		}
		if !ok {
			missing = append(missing, id)
		}
	}
	return missing
}

// coverScore gives the overlap of a subset and whether it covers each
// harness that has an allowed folder.
func (f Facts) coverScore(want []ID, cands []SkillFolder, sel []int, allowed map[ID]bool) (int, bool) {
	overlap := 0
	for _, id := range want {
		if !allowed[id] {
			continue
		}
		count := 0
		for _, i := range sel {
			if cands[i].Reads(id) {
				count++
			}
		}
		if count == 0 {
			return 0, false
		}
		if count > 1 && !f.Dedups(id) {
			overlap += count - 1
		}
	}
	return overlap, true
}

func maskIndices(mask, n int) []int {
	var sel []int
	for i := range n {
		if mask&(1<<i) != 0 {
			sel = append(sel, i)
		}
	}
	return sel
}

func (f Facts) buildCover(cands []SkillFolder, want []ID, best []int, missing []ID, allowed map[ID]bool) Cover {
	out := Cover{Missing: missing}
	for _, i := range best {
		out.Folders = append(out.Folders, cands[i])
	}
	for _, id := range want {
		if !allowed[id] {
			continue
		}
		reads := 0
		for _, folder := range out.Folders {
			if folder.Reads(id) {
				reads++
			}
		}
		if reads > 1 && !f.Dedups(id) {
			out.Twice = append(out.Twice, id)
		}
	}
	return out
}

// betterSubset is true when a has fewer folders or the same count and comes
// first in folder order.
func betterSubset(a, b []int) bool {
	if len(a) != len(b) {
		return len(a) < len(b)
	}
	for i := range a {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return false
}

// Plan plans the links of want in scope s.
func (p *Placer) Plan(want []SkillWant, s Scope) SkillPlan {
	var plan SkillPlan
	edited := map[string]bool{}
	removed := map[string]bool{}
	p.planEdited(s, &plan, edited, removed)
	planned := map[string]bool{}
	for _, w := range want {
		p.planWant(w, s, edited, planned, &plan)
	}
	p.planRemove(s, planned, removed, edited, &plan)
	slices.SortFunc(plan.Remove, func(a, b PlacedSkill) int { return strings.Compare(a.Link, b.Link) })
	return plan
}

// Apply makes the links of Add and Keep and removes the links of Remove. It
// gives the links of Add that it made. With DryRun it changes nothing and
// gives the links of Add.
func (p *Placer) Apply(ctx context.Context, plan SkillPlan) ([]SkillLink, error) {
	if p.dryRun {
		return slices.Clone(plan.Add), nil
	}
	var out []SkillLink
	var errs []error
	for _, l := range plan.Add {
		if err := p.applyLink(l, false); err != nil {
			errs = append(errs, &LinkError{Link: l.Link, Err: err})
			continue
		}
		out = append(out, l)
	}
	for _, l := range plan.Keep {
		if err := p.applyLink(l, true); err != nil {
			errs = append(errs, &LinkError{Link: l.Link, Err: err})
		}
	}
	for _, rec := range plan.Remove {
		if err := p.applyRemove(rec); err != nil {
			errs = append(errs, &LinkError{Link: rec.Link, Err: err})
			continue
		}
		p.placed.DropSkill(rec.Link)
	}
	return out, errors.Join(errs...)
}

// planEdited finds recorded links whose target changed and notes them.
func (p *Placer) planEdited(s Scope, plan *SkillPlan, edited, removed map[string]bool) {
	for _, rec := range p.placed.Skills {
		if !inScope(rec, s) || rec.Copy {
			continue
		}
		target, ok := linkTarget(rec.Link)
		if !ok || samePath(target, rec.Target) {
			continue
		}
		edited[rec.Link] = true
		removed[rec.Link] = true
		plan.Notes = append(plan.Notes, SkillNote{Kind: NoteEdited, Skill: rec.Skill,
			Path: rec.Link, Text: fmt.Sprintf("%s: the link target changed; left it", rec.Link)})
		plan.Remove = append(plan.Remove, rec)
	}
}

func (p *Placer) planWant(w SkillWant, s Scope, edited, planned map[string]bool, plan *SkillPlan) {
	if strings.TrimSpace(w.Name) == "" {
		return
	}
	targets := p.blockUser(p.targets(w), w, s, edited, plan)
	if len(targets) == 0 {
		return
	}
	var variants []ID
	for _, id := range targets {
		if _, ok := w.Variants[id]; ok {
			variants = append(variants, id)
		}
	}
	for _, id := range variants {
		p.planVariant(w, id, s, edited, planned, plan)
	}
	var main []ID
	for _, id := range targets {
		if _, ok := w.Variants[id]; !ok {
			main = append(main, id)
		}
	}
	if len(main) > 0 {
		p.planMain(w, main, s, edited, planned, plan)
	}
}

func (p *Placer) planVariant(w SkillWant, id ID, s Scope, edited, planned map[string]bool, plan *SkillPlan) {
	cov := p.facts.Cover([]ID{id}, s)
	p.noteMissing(&SkillNote{Skill: w.Name}, cov, plan)
	for _, folder := range cov.Folders {
		p.addLink(plan, w, w.Variants[id], []ID{id}, filepath.Join(folder.Path, w.Name), s, edited, planned)
	}
}

func (p *Placer) planMain(w SkillWant, main []ID, s Scope, edited, planned map[string]bool, plan *SkillPlan) {
	cov := p.facts.Cover(main, s)
	p.noteMissing(&SkillNote{Skill: w.Name}, cov, plan)
	for _, id := range cov.Twice {
		plan.Notes = append(plan.Notes, SkillNote{Kind: NoteTwice, Skill: w.Name, Harnesses: []ID{id},
			Text: fmt.Sprintf("%s sees it two times", id)})
	}
	for _, folder := range cov.Folders {
		var hs []ID
		for _, id := range main {
			if folder.Reads(id) {
				hs = append(hs, id)
			}
		}
		p.addLink(plan, w, w.Target, hs, filepath.Join(folder.Path, w.Name), s, edited, planned)
	}
}

func (p *Placer) noteMissing(w *SkillNote, cov Cover, plan *SkillPlan) {
	for _, miss := range cov.Missing {
		plan.Notes = append(plan.Notes, SkillNote{Kind: NoteNoCover, Skill: w.Skill, Harnesses: []ID{miss},
			Text: fmt.Sprintf("%s has no skill folder for %s", miss, w.Skill)})
	}
}

// planRemove removes the owned links of the scope that no want keeps.
func (p *Placer) planRemove(s Scope, planned, removed, edited map[string]bool, plan *SkillPlan) {
	for _, rec := range p.placed.Skills {
		if !inScope(rec, s) || planned[rec.Link] || removed[rec.Link] || edited[rec.Link] {
			continue
		}
		plan.Remove = append(plan.Remove, rec)
	}
}

// targets gives the installed harnesses of a want.
func (p *Placer) targets(w SkillWant) []ID {
	var out []ID
	for _, id := range p.installed {
		if len(w.Harnesses) > 0 {
			if !slices.Contains(w.Harnesses, id) {
				continue
			}
		} else if !p.facts.HasSkillFolder(id) {
			continue
		}
		out = append(out, id)
	}
	return out
}

// blockUser leaves each harness that sees an entry of the user at the
// skill name. It gives the remaining targets and adds the notes.
func (p *Placer) blockUser(targets []ID, w SkillWant, s Scope, edited map[string]bool, plan *SkillPlan) []ID {
	blocked := map[ID]bool{}
	noted := map[string]bool{}
	for _, folder := range p.blockFolders(s) {
		path := filepath.Join(folder.Path, w.Name)
		if folder.VendorOnly || !exists(path) {
			continue
		}
		affected := affectedTargets(folder, targets, blocked)
		if len(affected) == 0 || p.allowsExisting(path, w, folder, affected, s) {
			continue
		}
		for _, id := range affected {
			blocked[id] = true
		}
		p.noteBlocked(path, w, affected, edited, noted, plan)
	}
	var out []ID
	for _, id := range targets {
		if !blocked[id] {
			out = append(out, id)
		}
	}
	return out
}

func (p *Placer) blockFolders(s Scope) []SkillFolder {
	if s.Project == "" {
		return p.facts.SkillFolders()
	}
	return append(p.facts.SkillFolders(), p.facts.ProjectSkillFolders(s.Project)...)
}

func affectedTargets(folder SkillFolder, targets []ID, blocked map[ID]bool) []ID {
	var out []ID
	for _, id := range targets {
		if folder.Reads(id) && !blocked[id] {
			out = append(out, id)
		}
	}
	return out
}

func (p *Placer) allowsExisting(path string, w SkillWant, folder SkillFolder, affected []ID, s Scope) bool {
	userFolder := s.Project != "" && !folder.Project
	return !userFolder && p.isOwnedOrAdoptable(path, w, folder, affected)
}

func (p *Placer) noteBlocked(path string, w SkillWant, affected []ID, edited, noted map[string]bool, plan *SkillPlan) {
	if edited[path] || noted[path] {
		return
	}
	noted[path] = true
	kind := NoteYours
	text := fmt.Sprintf("%s: yours; left it", path)
	if edited[path] {
		kind = NoteEdited
		text = fmt.Sprintf("%s: the link target changed; left it", path)
	}
	plan.Notes = append(plan.Notes, SkillNote{Kind: kind, Skill: w.Name, Path: path, Harnesses: affected, Text: text})
}

// isOwnedOrAdoptable is true when an existing entry is a link that toolbed
// made, a recorded copy, or an unlisted link to the target of the want.
func (p *Placer) isOwnedOrAdoptable(path string, w SkillWant, folder SkillFolder, affected []ID) bool {
	if rec, ok := p.placed.Skill(path); ok {
		if rec.Copy {
			return isDir(path)
		}
		t, ok := linkTarget(path)
		return ok && samePath(t, rec.Target)
	}
	if p.placed.OwnsLink(path, p.store) {
		return true
	}
	t, ok := linkTarget(path)
	if !ok {
		return false
	}
	desired := w.Target
	for _, id := range affected {
		if v, ok := w.Variants[id]; ok {
			desired = v
		}
	}
	return samePath(t, desired)
}

// addLink adds one link to the plan, or keeps the existing link or adopts
// an unlisted link to the desired target.
func (p *Placer) addLink(plan *SkillPlan, w SkillWant, target string, hs []ID, path string, s Scope, edited, planned map[string]bool) {
	path = absPath(path)
	if planned[path] || edited[path] {
		return
	}
	target = absPath(target)
	link := SkillLink{Link: path, Target: target, Tool: w.Tool, Skill: w.Name,
		Harnesses: slices.Clone(hs), Project: s.Project}
	if rec, ok := p.placed.Skill(path); ok {
		if rec.Copy {
			if isDir(path) {
				plan.Keep = append(plan.Keep, link)
				planned[path] = true
				return
			}
			plan.Add = append(plan.Add, link)
			planned[path] = true
			return
		}
		if t, ok := linkTarget(path); ok && samePath(t, rec.Target) && samePath(rec.Target, target) {
			plan.Keep = append(plan.Keep, link)
			planned[path] = true
			return
		}
		plan.Add = append(plan.Add, link)
		planned[path] = true
		return
	}
	if exists(path) {
		if t, ok := linkTarget(path); ok && samePath(t, target) {
			plan.Keep = append(plan.Keep, link)
			planned[path] = true
			return
		}
		plan.Notes = append(plan.Notes, SkillNote{Kind: NoteYours, Skill: w.Name, Path: path,
			Harnesses: slices.Clone(hs), Text: fmt.Sprintf("%s: yours; left it", path)})
		return
	}
	plan.Add = append(plan.Add, link)
	planned[path] = true
}

// applyLink makes one link or updates one copy.
func (p *Placer) applyLink(l SkillLink, keep bool) error {
	rec, hasRec := p.placed.Skill(l.Link)
	if hasRec && rec.Copy {
		return p.applyCopy(l)
	}
	if exists(l.Link) {
		return p.replaceExisting(l, rec, hasRec, keep)
	}
	return p.makeOrCopy(l)
}

func (p *Placer) applyCopy(l SkillLink) error {
	if isDir(l.Link) {
		if same, err := sameHash(l.Link, l.Target); err == nil && same {
			p.placed.SetSkill(placedOf(l, true))
			return nil
		}
	}
	if err := os.RemoveAll(l.Link); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return p.copyLink(l)
}

func (p *Placer) replaceExisting(l SkillLink, rec PlacedSkill, hasRec, keep bool) error {
	if t, ok := linkTarget(l.Link); ok && samePath(t, l.Target) && (keep || hasRec) {
		p.placed.SetSkill(placedOf(l, false))
		return nil
	}
	if !hasRec {
		return fmt.Errorf("%s exists and is not a link of toolbed", l.Link)
	}
	if t, ok := linkTarget(l.Link); !ok || !samePath(t, rec.Target) {
		return fmt.Errorf("%s is no longer a link of toolbed", l.Link)
	}
	if err := os.Remove(l.Link); err != nil {
		return err
	}
	return p.makeOrCopy(l)
}

func (p *Placer) makeOrCopy(l SkillLink) error {
	if err := os.MkdirAll(filepath.Dir(l.Link), 0o700); err != nil {
		return err
	}
	err := makeLink(l.Target, l.Link)
	if errors.Is(err, errNoLink) {
		return p.copyLink(l)
	}
	if err != nil {
		return err
	}
	p.placed.SetSkill(placedOf(l, false))
	return nil
}

// copyLink copies the target folder to the link path.
func (p *Placer) copyLink(l SkillLink) error {
	if err := os.MkdirAll(filepath.Dir(l.Link), 0o700); err != nil {
		return err
	}
	if err := copySkillDir(l.Target, l.Link); err != nil {
		return err
	}
	p.placed.SetSkill(placedOf(l, true))
	return nil
}

func placedOf(l SkillLink, copy bool) PlacedSkill {
	return PlacedSkill{Link: l.Link, Target: l.Target, Tool: l.Tool, Skill: l.Skill, Project: l.Project, Copy: copy}
}

// applyRemove removes one owned link or copy when it is still ours.
func (p *Placer) applyRemove(rec PlacedSkill) error {
	if rec.Copy {
		if !isDir(rec.Link) {
			return nil
		}
		same, err := sameHash(rec.Link, rec.Target)
		if err != nil || !same {
			return nil
		}
		return os.RemoveAll(rec.Link)
	}
	t, ok := linkTarget(rec.Link)
	if !ok || !samePath(t, rec.Target) {
		return nil
	}
	underStore := under(t, p.store)
	underProject := rec.Project != "" && under(t, rec.Project)
	if !underStore && !underProject {
		return nil
	}
	if err := os.Remove(rec.Link); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func inScope(rec PlacedSkill, s Scope) bool {
	if s.Project == "" {
		return rec.Project == ""
	}
	return samePath(rec.Project, s.Project)
}

func under(path, root string) bool {
	if root == "" {
		return false
	}
	rel, err := filepath.Rel(absPath(root), absPath(path))
	if err != nil || filepath.IsAbs(rel) || rel == "." {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func samePath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return filepath.Clean(absPath(a)) == filepath.Clean(absPath(b))
}

func exists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

func isDir(p string) bool {
	st, err := os.Lstat(p)
	return err == nil && st.IsDir() && st.Mode()&os.ModeSymlink == 0
}

func sameHash(a, b string) (bool, error) {
	ha, err := skillDirHash(a)
	if err != nil {
		return false, err
	}
	hb, err := skillDirHash(b)
	if err != nil {
		return false, err
	}
	return ha == hb, nil
}

// skillDirHash hashes one skill folder with the same algorithm as the root
// package.
func skillDirHash(dir string) (string, error) {
	fsys := os.DirFS(dir)
	var paths []string
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return fmt.Errorf("walk %s: %w", p, err)
		}
		if p == "." {
			return nil
		}
		if d.IsDir() && d.Name() == ".git" {
			return fs.SkipDir
		}
		if d.Name() == ".DS_Store" {
			return nil
		}
		paths = append(paths, p)
		return nil
	})
	if err != nil {
		return "", err
	}
	slices.Sort(paths)
	h := sha256.New()
	write := func(v string) { fmt.Fprintf(h, "%d:%s", len(v), v) }
	for _, p := range paths {
		fi, err := fs.Lstat(fsys, p)
		if err != nil {
			return "", fmt.Errorf("stat %s: %w", p, err)
		}
		write(p)
		switch {
		case fi.Mode()&fs.ModeSymlink != 0:
			target, err := fs.ReadLink(fsys, p)
			if err != nil {
				return "", fmt.Errorf("read link %s: %w", p, err)
			}
			write("link")
			write(target)
		case fi.IsDir():
			write("dir")
		case fi.Mode().IsRegular():
			data, err := fs.ReadFile(fsys, p)
			if err != nil {
				return "", fmt.Errorf("read %s: %w", p, err)
			}
			write("file")
			if fi.Mode().Perm()&0o111 != 0 {
				write("x")
			} else {
				write("-")
			}
			write(string(data))
		default:
			return "", fmt.Errorf("read %s: unsupported file type %v", p, fi.Mode().Type())
		}
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil)), nil
}

// copySkillDir copies a skill folder to dst.
func copySkillDir(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return fmt.Errorf("copy %s: %w", p, err)
		}
		if p == src {
			return os.MkdirAll(dst, 0o700)
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return fmt.Errorf("copy %s: %w", p, err)
		}
		target := filepath.Join(dst, rel)
		fi, err := os.Lstat(p)
		if err != nil {
			return fmt.Errorf("copy %s: %w", p, err)
		}
		switch {
		case fi.Mode()&os.ModeSymlink != 0:
			link, err := os.Readlink(p)
			if err != nil {
				return fmt.Errorf("copy %s: %w", p, err)
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
				return err
			}
			return os.Symlink(link, target)
		case fi.IsDir():
			return os.MkdirAll(target, 0o700)
		case fi.Mode().IsRegular():
			if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
				return err
			}
			mode := os.FileMode(0o600)
			if fi.Mode().Perm()&0o111 != 0 {
				mode = 0o700
			}
			data, err := os.ReadFile(p)
			if err != nil {
				return fmt.Errorf("copy %s: %w", p, err)
			}
			if err := os.WriteFile(target, data, mode); err != nil {
				return fmt.Errorf("copy %s: %w", p, err)
			}
			return nil
		default:
			return fmt.Errorf("copy %s: unsupported file type %v", p, fi.Mode().Type())
		}
	})
}
