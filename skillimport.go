package toolbed

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/trebi-ai/agent-toolbed/harness"
)

// SkillChoice is the answer to a skill import question.
type SkillChoice string

// The answers to a skill import question.
const (
	ChoiceKeep  SkillChoice = "keep"
	ChoiceBoth  SkillChoice = "both"
	ChoiceLeave SkillChoice = "leave"
	ChoiceOnly  SkillChoice = "only"
	ChoiceAll   SkillChoice = "all"
)

// SkillDecision answers one skill import question.
type SkillDecision struct {
	Choice SkillChoice           `json:"choice"`
	Hash   string                `json:"hash,omitempty"`
	For    map[harness.ID]string `json:"for,omitempty"`
}

// ImportSkillsOptions configures ImportSkills.
type ImportSkillsOptions struct {
	Select    []string
	Decisions map[string]SkillDecision
	DryRun    bool
	Now       time.Time
}

// SkillImportAction names what an import step does.
type SkillImportAction string

// The actions of skill import steps.
const (
	ImportOwn          SkillImportAction = "own"
	ImportCommand      SkillImportAction = "command"
	ImportLocal        SkillImportAction = "local"
	ImportVariant      SkillImportAction = "variant"
	ImportRemoveBroken SkillImportAction = "remove_broken"
	ImportAdopt        SkillImportAction = "adopt"
	ImportLeave        SkillImportAction = "leave"
)

// SkillImportStep is one skill that an import changes.
type SkillImportStep struct {
	Name     string            `json:"name"`
	Action   SkillImportAction `json:"action"`
	Spec     *SkillSpec        `json:"spec,omitempty"`
	Replaces []string          `json:"replaces,omitempty"`
	Note     string            `json:"note,omitempty"`
}

// SkillImportReport is the result of ImportSkills.
type SkillImportReport struct {
	Stamp  string            `json:"stamp,omitempty"`
	Steps  []SkillImportStep `json:"steps"`
	Config *Change           `json:"config,omitempty"`
	Sync   *SyncReport       `json:"sync,omitempty"`
	Backup string            `json:"backup,omitempty"`
	Notes  []string          `json:"notes,omitempty"`
}

// SkillBackup is the manifest of one skill import backup.
type SkillBackup struct {
	Stamp       string        `json:"stamp"`
	At          time.Time     `json:"at"`
	Entries     []BackupEntry `json:"entries"`
	Links       []string      `json:"links,omitempty"`
	Config      string        `json:"config"`
	Lock        string        `json:"lock"`
	ConfigAfter string        `json:"config_after"`
	LockAfter   string        `json:"lock_after"`
}

// BackupEntry is one replaced skill entry in a backup.
type BackupEntry struct {
	Path   string         `json:"path"`
	Backup string         `json:"backup"`
	Kind   SkillEntryKind `json:"kind"`
	Target string         `json:"target,omitempty"`
	Hash   string         `json:"hash,omitempty"`
}

// UndoOptions configures UndoSkills.
type UndoOptions struct {
	DryRun bool
}

// SkillUndoReport is the result of UndoSkills.
type SkillUndoReport struct {
	Stamp    string   `json:"stamp"`
	Restored []string `json:"restored"`
	Removed  []string `json:"removed"`
	Skipped  []string `json:"skipped,omitempty"`
	Config   bool     `json:"config"`
	Lock     bool     `json:"lock"`
}

// skillImportPlan is one step with the content that it copies.
type skillImportPlan struct {
	step    SkillImportStep
	entries []SkillEntry
	copies  []skillCopy
	index   int
	skip    bool
}

// skillCopy is one content folder to copy into the store under name.
type skillCopy struct {
	name string
	dir  string
	hash string
}

// ImportSkills adopts the skill entries of the harness folders.
func (b *Bed) ImportSkills(ctx context.Context, o ImportSkillsOptions) (SkillImportReport, error) { //nolint:gocyclo // one branch per plan and answer
	dry := o.DryRun || b.dryRun
	if !dry {
		if err := b.writable(); err != nil {
			return SkillImportReport{}, err
		}
	}
	scan, err := b.ScanSkills(ctx, ScanOptions{})
	if err != nil {
		return SkillImportReport{}, err
	}
	report := SkillImportReport{Steps: []SkillImportStep{}}
	plans, err := b.planSkillImport(ctx, scan, o, &report)
	if err != nil {
		return report, err
	}
	if len(plans) == 0 {
		return report, nil
	}
	if dry {
		return report, nil
	}
	actionable := false
	for _, p := range plans {
		if p.step.Action != ImportLeave {
			actionable = true
			break
		}
	}
	if !actionable {
		return report, nil
	}
	detail := make([]string, 0, len(plans))
	for _, p := range plans {
		detail = append(detail, skillStepLine(p.step))
	}
	ok := false
	if b.asker == nil && o.Decisions != nil {
		ok = true
	} else {
		var err error
		ok, err = b.confirm(ctx, Question{Kind: AskApplyPlan, Subject: "skills",
			Text: "Apply the skill import?", Detail: detail, Default: false})
		if err != nil {
			return report, err
		}
	}
	if !ok {
		return report, ErrCanceled
	}
	now := o.Now
	if now.IsZero() {
		now = time.Now()
	}
	stamp := now.Format("20060102-150405")
	report.Stamp = stamp
	report.Backup = filepath.Join(b.home.Backups(), stamp, "skills")
	report.Steps = stepsOfPlans(plans)
	if err := b.applySkillImport(ctx, plans, scan, report.Stamp, report.Backup, now.UTC(), &report); err != nil {
		return report, err
	}
	return report, nil
}

// stepsOfPlans gives the steps of the plans in order.
func stepsOfPlans(plans []*skillImportPlan) []SkillImportStep {
	out := make([]SkillImportStep, 0, len(plans))
	for _, p := range plans {
		out = append(out, p.step)
	}
	return out
}

// planSkillImport builds one plan for each group.
func (b *Bed) planSkillImport(ctx context.Context, scan SkillScan, o ImportSkillsOptions, report *SkillImportReport) ([]*skillImportPlan, error) {
	var plans []*skillImportPlan
	for _, g := range scan.Groups {
		if len(o.Select) > 0 && !slices.Contains(o.Select, g.Name) {
			continue
		}
		var plan *skillImportPlan
		var err error
		switch g.Kind {
		case GroupVendor, GroupManaged, GroupNotSkill:
			continue
		case GroupBroken:
			plan = b.brokenSkillPlan(g)
		case GroupProduct:
			plan = b.productSkillPlan(g)
		case GroupSame:
			plan, err = b.sameSkillPlan(ctx, g)
		case GroupConflict:
			plan, err = b.conflictSkillPlan(ctx, g, o)
		case GroupOneHarness:
			plan, err = b.oneHarnessSkillPlan(ctx, g, o)
		}
		if err != nil {
			return nil, err
		}
		if plan == nil {
			continue
		}
		plan.index = len(report.Steps)
		report.Steps = append(report.Steps, plan.step)
		plans = append(plans, plan)
	}
	return plans, nil
}

func (b *Bed) brokenSkillPlan(g SkillGroup) *skillImportPlan {
	return &skillImportPlan{step: SkillImportStep{Name: g.Name, Action: ImportRemoveBroken,
		Replaces: entryPaths(g.Entries)}, entries: g.Entries}
}

func (b *Bed) productSkillPlan(g SkillGroup) *skillImportPlan {
	label := ""
	matched := false
	for _, e := range g.Entries {
		if e.Product != "" && label == "" {
			label = e.Product
		}
		if e.Real != "" && b.productDeclaresLocal(g.Name, e.Real) {
			matched = true
		}
	}
	if matched {
		return &skillImportPlan{step: SkillImportStep{Name: g.Name, Action: ImportAdopt}, entries: g.Entries}
	}
	if label == "" {
		label = "a product"
	}
	return &skillImportPlan{step: SkillImportStep{Name: g.Name, Action: ImportLeave,
		Note: "owned by " + label}, entries: g.Entries}
}

// productDeclaresLocal is true when a product layer declares name with a
// local source that is the folder target.
func (b *Bed) productDeclaresLocal(name, target string) bool {
	want := resolveClean(target)
	for _, l := range b.allLayers() {
		if l.Name != LayerProduct {
			continue
		}
		spec, ok := l.Tools[name]
		if !ok || spec.Skills == nil || spec.Skills.Kind() != SkillLocal {
			continue
		}
		if dir, ok := b.localSkillTarget(*spec.Skills, filepath.Dir(l.Path), name); ok && resolveClean(dir) == want {
			return true
		}
	}
	return false
}

func (b *Bed) sameSkillPlan(ctx context.Context, g SkillGroup) (*skillImportPlan, error) {
	scanHash := firstHash(g.Entries)
	note := ""
	if g.Pointer != "" {
		probe, err := b.ProbeSkills(ctx, g.Pointer)
		if err != nil {
			return nil, err
		}
		if probe.Setup {
			note = "the CLI gives a newer pointer"
			if probe.hashes[g.Name] != "" && probe.hashes[g.Name] == scanHash {
				note = "same pointer text"
			}
			spec := &SkillSpec{Command: []string{g.Pointer, "skills", "--setup", "{dir}"}}
			return &skillImportPlan{step: SkillImportStep{Name: g.Name, Action: ImportCommand,
				Spec: spec, Replaces: entryPaths(g.Entries), Note: note},
				entries: g.Entries, copies: b.copiesFor(g, spec, []string{g.Name})}, nil
		}
		if _, err := b.env.LookPath(g.Pointer); err != nil {
			note = fmt.Sprintf("the CLI %s is not on PATH", g.Pointer)
		} else {
			note = fmt.Sprintf("the CLI %s gives no skill setup", g.Pointer)
		}
	}
	if target, ok := b.groupLocalTarget(g, nil); ok {
		spec := b.localSpec(target, nil)
		return &skillImportPlan{step: SkillImportStep{Name: g.Name, Action: ImportLocal,
			Spec: &spec, Replaces: entryPaths(g.Entries), Note: note},
			entries: g.Entries, copies: b.copiesFor(g, &spec, []string{g.Name})}, nil
	}
	spec := &SkillSpec{From: SkillSource(SkillOwn)}
	return &skillImportPlan{step: SkillImportStep{Name: g.Name, Action: ImportOwn,
		Spec: spec, Replaces: entryPaths(g.Entries), Note: note},
		entries: g.Entries, copies: b.copiesFor(g, spec, []string{g.Name})}, nil
}

func (b *Bed) oneHarnessSkillPlan(ctx context.Context, g SkillGroup, o ImportSkillsOptions) (*skillImportPlan, error) {
	decision, err := b.oneHarnessDecision(ctx, g, o)
	if err != nil {
		return nil, err
	}
	if decision.Choice == ChoiceLeave {
		return &skillImportPlan{step: SkillImportStep{Name: g.Name, Action: ImportLeave,
			Note: "left unmanaged"}, entries: g.Entries}, nil
	}
	var hs []harness.ID
	if decision.Choice == ChoiceOnly && len(g.Harnesses) > 0 {
		hs = []harness.ID{g.Harnesses[0]}
	}
	var spec *SkillSpec
	action := ImportOwn
	if target, ok := b.groupLocalTarget(g, nil); ok {
		s := b.localSpec(target, hs)
		spec, action = &s, ImportLocal
	} else {
		spec = &SkillSpec{From: SkillSource(SkillOwn), Harnesses: hs}
	}
	return &skillImportPlan{step: SkillImportStep{Name: g.Name, Action: action,
		Spec: spec, Replaces: entryPaths(g.Entries)},
		entries: g.Entries, copies: b.copiesFor(g, spec, []string{g.Name})}, nil
}

func (b *Bed) conflictSkillPlan(ctx context.Context, g SkillGroup, o ImportSkillsOptions) (*skillImportPlan, error) {
	defaultHash := defaultGroupHash(g)
	decision, err := b.conflictDecision(ctx, g, o, defaultHash)
	if err != nil {
		return nil, err
	}
	switch decision.Choice {
	case ChoiceLeave:
		return &skillImportPlan{step: SkillImportStep{Name: g.Name, Action: ImportLeave,
			Note: "left unmanaged"}, entries: g.Entries}, nil
	case ChoiceBoth:
		forHash := decision.For
		if len(forHash) == 0 {
			forHash = autoBothFor(g, defaultHash)
		}
		baseHash := cmp.Or(decision.Hash, defaultHash)
		spec := &SkillSpec{From: SkillSource(SkillOwn), For: map[harness.ID]string{}}
		copies := []skillCopy{{name: g.Name, dir: representativeDir(g.Entries, baseHash), hash: baseHash}}
		for _, h := range slices.Sorted(maps.Keys(forHash)) {
			vhash := forHash[h]
			vname := g.Name + "@" + string(h)
			spec.For[h] = vname
			copies = append(copies, skillCopy{name: vname, dir: representativeDir(g.Entries, vhash), hash: vhash})
		}
		return &skillImportPlan{step: SkillImportStep{Name: g.Name, Action: ImportVariant,
			Spec: spec, Replaces: entryPaths(g.Entries)},
			entries: g.Entries, copies: dedupeCopies(copies)}, nil
	default:
		hash := cmp.Or(decision.Hash, defaultHash)
		spec := &SkillSpec{From: SkillSource(SkillOwn)}
		copies := []skillCopy{{name: g.Name, dir: representativeDir(g.Entries, hash), hash: hash}}
		return &skillImportPlan{step: SkillImportStep{Name: g.Name, Action: ImportOwn,
			Spec: spec, Replaces: entryPaths(g.Entries)},
			entries: g.Entries, copies: dedupeCopies(copies)}, nil
	}
}

// conflictDecision answers the conflict question for one group.
func (b *Bed) conflictDecision(ctx context.Context, g SkillGroup, o ImportSkillsOptions, defaultHash string) (SkillDecision, error) {
	if d, ok := o.Decisions[g.Name]; ok {
		return normalizeConflictDecision(d, g, defaultHash), nil
	}
	both := bothOffered(b.Facts(), g, defaultHash)
	opts := b.conflictOptions(g, defaultHash, both)
	if b.asker == nil {
		return SkillDecision{}, ErrNeedsAnswer
	}
	keys, err := b.choose(ctx, Question{Kind: AskSkillConflict, Subject: g.Name,
		Text: fmt.Sprintf("%s: %d versions", g.Name, len(g.Hashes))}, opts)
	if err != nil {
		return SkillDecision{}, err
	}
	if len(keys) == 0 {
		return SkillDecision{}, ErrNeedsAnswer
	}
	return conflictDecisionFromKey(keys[0], g, defaultHash, both), nil
}

func (b *Bed) oneHarnessDecision(ctx context.Context, g SkillGroup, o ImportSkillsOptions) (SkillDecision, error) {
	if d, ok := o.Decisions[g.Name]; ok {
		if d.Choice == "" {
			d.Choice = ChoiceOnly
		}
		return d, nil
	}
	h := harness.ID("")
	if len(g.Harnesses) > 0 {
		h = g.Harnesses[0]
	}
	opts := []Option{
		{Key: string(ChoiceOnly), Label: fmt.Sprintf("keep it in %s only", h), Selected: true},
		{Key: string(ChoiceAll), Label: "give it to all harnesses"},
		{Key: string(ChoiceLeave), Label: "leave unmanaged"},
	}
	if b.asker == nil {
		return SkillDecision{}, ErrNeedsAnswer
	}
	keys, err := b.choose(ctx, Question{Kind: AskOneHarness, Subject: g.Name,
		Text: fmt.Sprintf("%s: only %s sees it", g.Name, h)}, opts)
	if err != nil {
		return SkillDecision{}, err
	}
	if len(keys) == 0 {
		return SkillDecision{}, ErrNeedsAnswer
	}
	switch SkillChoice(keys[0]) {
	case ChoiceAll:
		return SkillDecision{Choice: ChoiceAll}, nil
	case ChoiceLeave:
		return SkillDecision{Choice: ChoiceLeave}, nil
	default:
		return SkillDecision{Choice: ChoiceOnly}, nil
	}
}

func (b *Bed) conflictOptions(g SkillGroup, defaultHash string, both bool) []Option {
	var opts []Option
	for _, hash := range orderedHashes(g, defaultHash) {
		entries := entriesWithHash(g.Entries, hash)
		opts = append(opts, Option{Key: hash, Label: hashOptionLabel(entries),
			Selected: hash == defaultHash})
	}
	if both {
		opts = append(opts, Option{Key: string(ChoiceBoth), Label: "keep both per harness"})
	}
	opts = append(opts, Option{Key: string(ChoiceLeave), Label: "leave unmanaged"})
	return opts
}

func normalizeConflictDecision(d SkillDecision, g SkillGroup, defaultHash string) SkillDecision {
	if d.Choice == "" {
		d.Choice = ChoiceKeep
	}
	switch d.Choice {
	case ChoiceKeep:
		if d.Hash == "" {
			d.Hash = defaultHash
		}
	case ChoiceBoth:
		if len(d.For) == 0 {
			d.For = autoBothFor(g, defaultHash)
		}
		if d.Hash == "" {
			d.Hash = defaultHash
		}
	}
	return d
}

func conflictDecisionFromKey(key string, g SkillGroup, defaultHash string, both bool) SkillDecision {
	switch key {
	case string(ChoiceBoth):
		if both {
			return SkillDecision{Choice: ChoiceBoth, Hash: defaultHash, For: autoBothFor(g, defaultHash)}
		}
		return SkillDecision{Choice: ChoiceLeave}
	case string(ChoiceLeave):
		return SkillDecision{Choice: ChoiceLeave}
	default:
		if slices.Contains(g.Hashes, key) {
			return SkillDecision{Choice: ChoiceKeep, Hash: key}
		}
		return SkillDecision{Choice: ChoiceKeep, Hash: defaultHash}
	}
}

// defaultGroupHash gives the hash that most entries hold, then the newest.
func defaultGroupHash(g SkillGroup) string {
	if len(g.Hashes) == 0 {
		return ""
	}
	best := g.Hashes[0]
	bestCount := 0
	var bestTime time.Time
	for _, hash := range g.Hashes {
		entries := entriesWithHash(g.Entries, hash)
		newest := time.Time{}
		for _, e := range entries {
			if e.ModTime.After(newest) {
				newest = e.ModTime
			}
		}
		if len(entries) > bestCount || (len(entries) == bestCount && newest.After(bestTime)) ||
			(len(entries) == bestCount && newest.Equal(bestTime) && hash < best) {
			best, bestCount, bestTime = hash, len(entries), newest
		}
	}
	return best
}

func orderedHashes(g SkillGroup, defaultHash string) []string {
	out := slices.Clone(g.Hashes)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i] == defaultHash {
			return true
		}
		if out[j] == defaultHash {
			return false
		}
		return out[i] < out[j]
	})
	return out
}

func bothOffered(facts harness.Facts, g SkillGroup, defaultHash string) bool {
	if len(g.Hashes) != 2 {
		return false
	}
	other := g.Hashes[0]
	if other == defaultHash {
		other = g.Hashes[1]
	}
	seen := map[harness.ID]bool{}
	for _, e := range g.Entries {
		if e.Hash != other {
			continue
		}
		for _, h := range e.Harnesses {
			seen[h] = true
		}
	}
	if len(seen) == 0 {
		return false
	}
	for _, h := range slices.Sorted(maps.Keys(seen)) {
		cov := facts.Cover([]harness.ID{h}, harness.Scope{})
		if len(cov.Folders) == 0 {
			return false
		}
	}
	return true
}

func autoBothFor(g SkillGroup, defaultHash string) map[harness.ID]string {
	forHash := map[harness.ID]string{}
	if len(g.Hashes) != 2 {
		return forHash
	}
	other := g.Hashes[0]
	if other == defaultHash {
		other = g.Hashes[1]
	}
	for _, e := range g.Entries {
		if e.Hash != other {
			continue
		}
		for _, h := range e.Harnesses {
			forHash[h] = other
		}
	}
	return forHash
}

func hashOptionLabel(entries []SkillEntry) string {
	var folders []string
	var bytes int64
	newest := time.Time{}
	for _, e := range entries {
		if !slices.Contains(folders, e.Folder) {
			folders = append(folders, e.Folder)
		}
		bytes += e.Bytes
		if e.ModTime.After(newest) {
			newest = e.ModTime
		}
	}
	return fmt.Sprintf("%s · %d B · %s", strings.Join(folders, ", "), bytes, newest.Format(time.RFC3339))
}

func entriesWithHash(entries []SkillEntry, hash string) []SkillEntry {
	var out []SkillEntry
	for _, e := range entries {
		if e.Hash == hash {
			out = append(out, e)
		}
	}
	return out
}

func firstHash(entries []SkillEntry) string {
	for _, e := range entries {
		if e.Hash != "" {
			return e.Hash
		}
	}
	return ""
}

func entryPaths(entries []SkillEntry) []string {
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.Path)
	}
	return out
}

func representativeDir(entries []SkillEntry, hash string) string {
	for _, e := range entries {
		if e.Hash == hash && e.Real != "" {
			return e.Real
		}
	}
	for _, e := range entries {
		if e.Hash == hash && e.Path != "" {
			if real, err := filepath.EvalSymlinks(e.Path); err == nil {
				return absPath(real)
			}
		}
	}
	for _, e := range entries {
		if e.Real != "" {
			return e.Real
		}
	}
	return ""
}

func (b *Bed) copiesFor(g SkillGroup, spec *SkillSpec, names []string) []skillCopy {
	hash := firstHash(g.Entries)
	dir := representativeDir(g.Entries, hash)
	out := make([]skillCopy, 0, len(names))
	for _, name := range names {
		out = append(out, skillCopy{name: name, dir: dir, hash: hash})
	}
	_ = spec
	return dedupeCopies(out)
}

func dedupeCopies(in []skillCopy) []skillCopy {
	seen := map[string]bool{}
	var out []skillCopy
	for _, c := range in {
		if c.name == "" || seen[c.name] {
			continue
		}
		seen[c.name] = true
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b skillCopy) int { return cmp.Compare(a.name, b.name) })
	return out
}

// groupLocalTarget gives the real folder of a group when it is outside every
// harness folder and all entries share it.
func (b *Bed) groupLocalTarget(g SkillGroup, folders []harness.SkillFolder) (string, bool) {
	if len(g.Entries) == 0 {
		return "", false
	}
	real := ""
	for _, e := range g.Entries {
		if e.Real == "" {
			return "", false
		}
		r := resolveClean(e.Real)
		if real == "" {
			real = r
		} else if real != r {
			return "", false
		}
	}
	if folders == nil {
		folders = b.Facts().SkillFolders()
	}
	for _, f := range folders {
		if withinDir(real, resolveClean(f.Path)) {
			return "", false
		}
	}
	return real, true
}

func (b *Bed) localSpec(target string, hs []harness.ID) SkillSpec {
	return SkillSpec{From: SkillSource("local:" + b.localTargetText(target)), Harnesses: hs}
}

// localTargetText writes a local folder with ~ when it is under the user home.
func (b *Bed) localTargetText(target string) string {
	home := resolveClean(b.env.Home)
	real := resolveClean(target)
	if home != "" {
		if rel, err := filepath.Rel(home, real); err == nil && rel != "." && !filepath.IsAbs(rel) &&
			rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return "~/" + filepath.ToSlash(rel)
		}
	}
	if p := b.tilde(target); strings.HasPrefix(p, "~") {
		return filepath.ToSlash(p)
	}
	return filepath.ToSlash(absPath(target))
}

func skillStepLine(s SkillImportStep) string { //nolint:gocyclo // one branch per action
	var line string
	switch s.Action {
	case ImportOwn:
		line = "+ " + s.Name + ": own"
		if s.Spec != nil && len(s.Spec.For) > 0 {
			var parts []string
			for _, h := range slices.Sorted(maps.Keys(s.Spec.For)) {
				parts = append(parts, string(h)+": "+s.Spec.For[h])
			}
			line += ", " + strings.Join(parts, ", ")
		} else if s.Spec != nil && len(s.Spec.Harnesses) > 0 {
			var hs []string
			for _, h := range s.Spec.Harnesses {
				hs = append(hs, string(h))
			}
			line += ", " + strings.Join(hs, ", ") + " only"
		}
	case ImportCommand:
		cmd := ""
		if s.Spec != nil {
			cmd = strings.Join(s.Spec.Command, " ")
		}
		line = fmt.Sprintf("+ %s: command source `%s` (%s)", s.Name, cmd, s.Note)
	case ImportLocal:
		from := ""
		if s.Spec != nil {
			from = string(s.Spec.From)
		}
		line = "+ " + s.Name + ": " + from
		if s.Spec != nil && len(s.Spec.Harnesses) > 0 {
			var hs []string
			for _, h := range s.Spec.Harnesses {
				hs = append(hs, string(h))
			}
			line += ", " + strings.Join(hs, ", ") + " only"
		}
	case ImportVariant:
		line = "+ " + s.Name + ": own"
		if s.Spec != nil && len(s.Spec.For) > 0 {
			var parts []string
			for _, h := range slices.Sorted(maps.Keys(s.Spec.For)) {
				parts = append(parts, string(h)+": "+s.Spec.For[h])
			}
			line += ", " + strings.Join(parts, ", ")
		}
	case ImportRemoveBroken:
		line = "- " + s.Name + ": remove broken link"
	case ImportAdopt:
		line = "= " + s.Name + ": adopt product link"
	case ImportLeave:
		line = "= " + s.Name + ": " + cmp.Or(s.Note, "left unmanaged")
	default:
		line = "+ " + s.Name
	}
	if s.Note != "" && s.Action == ImportOwn && !strings.Contains(line, s.Note) {
		line += " (" + s.Note + ")"
	}
	return line
}

// applySkillImport makes the backups, writes the config and lock, removes the
// replaced entries, and runs the skill sync.
func (b *Bed) applySkillImport(ctx context.Context, plans []*skillImportPlan, scan SkillScan, stamp, backupDir string, now time.Time, report *SkillImportReport) error { //nolint:funlen,gocyclo // one ordered import transaction
	unlock, err := b.beginWrite(ctx)
	if err != nil {
		return err
	}
	released := false
	defer func() {
		if !released {
			unlock()
		}
	}()
	beforeCfg, _ := b.cfg.Bytes()
	beforeLock, _ := b.lock.Bytes()
	if err := os.MkdirAll(backupDir, 0o700); err != nil {
		return fmt.Errorf("make %s: %w", backupDir, err)
	}
	cfgBackup := filepath.Join(backupDir, "toolbed.yaml")
	lockBackup := filepath.Join(backupDir, "toolbed.lock")
	manifest := &SkillBackup{Stamp: stamp, At: now, Config: cfgBackup, Lock: lockBackup}
	if err := b.writeConfigBackups(cfgBackup, lockBackup); err != nil {
		return err
	}
	if err := b.backupSkillEntries(plans, scan, backupDir, manifest); err != nil {
		return err
	}
	manifest.ConfigAfter = fileHash(b.cfg.Path())
	manifest.LockAfter = fileHash(b.lock.Path())
	if err := writeSkillManifest(backupDir, manifest); err != nil {
		return err
	}
	defer func() {
		manifest.ConfigAfter = fileHash(b.cfg.Path())
		manifest.LockAfter = fileHash(b.lock.Path())
		_ = writeSkillManifest(backupDir, manifest) // the return error wins
	}()
	// Recheck the entries after the backup and before any change.
	current, err := b.ScanSkills(ctx, ScanOptions{})
	if err != nil {
		return err
	}
	curByPath := entryByPath(current)
	applied := make([]*skillImportPlan, 0, len(plans))
	for _, p := range plans {
		if reason := changedReplacement(p, curByPath); reason != "" {
			p.skip = true
			report.Steps[p.index].Note = reason
			report.Notes = append(report.Notes, fmt.Sprintf("%s: %s", p.step.Name, reason))
			continue
		}
		applied = append(applied, p)
	}
	if len(applied) == 0 {
		return nil
	}
	cfgChanged, lockChanged, err := b.writeImportedSkills(applied)
	if err != nil {
		return err
	}
	afterCfg, _ := b.cfg.Bytes()
	afterLock, _ := b.lock.Bytes()
	_ = afterLock
	if hasImportedSpec(applied) {
		report.Config = &Change{File: b.cfg.Path(), Changed: cfgChanged, Before: beforeCfg, After: afterCfg}
	}
	if cfgChanged {
		if err := b.cfg.Save(); err != nil {
			return err
		}
	}
	if lockChanged {
		if err := b.lock.Save(); err != nil {
			return err
		}
	}
	if err := b.removeSkillEntries(ctx, applied, scan, backupDir, manifest); err != nil {
		return err
	}
	importedTools := importedToolNames(applied)
	unlock()
	released = true
	if len(importedTools) > 0 {
		beforePlaced, err := harness.LoadPlaced(b.home.Placed())
		if err != nil {
			return err
		}
		beforeSync := existingSkillPaths(b.Facts().SkillFolders())
		rep, err := b.Sync(ctx, SyncOptions{Parts: []Part{PartSkills}, Tools: importedTools})
		report.Sync = &rep
		if err != nil {
			return err
		}
		manifest.Links = linksCreatedSince(rep, beforeSync)
		if err := b.restorePlacedSkills(ctx, beforePlaced); err != nil {
			return err
		}
	}
	if _, err := b.ScanSkills(ctx, ScanOptions{Record: true}); err != nil {
		return err
	}
	_ = beforeLock
	return nil
}

func (b *Bed) writeConfigBackups(cfgBackup, lockBackup string) error {
	if data, err := os.ReadFile(b.cfg.Path()); err == nil {
		if err := writeFileMode(cfgBackup, data, 0o600); err != nil {
			return err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("read %s: %w", b.cfg.Path(), err)
	}
	if data, err := os.ReadFile(b.lock.Path()); err == nil {
		if err := writeFileMode(lockBackup, data, 0o600); err != nil {
			return err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("read %s: %w", b.lock.Path(), err)
	}
	return nil
}

func (b *Bed) backupSkillEntries(plans []*skillImportPlan, scan SkillScan, backupDir string, manifest *SkillBackup) error {
	folders := map[string]harness.SkillFolder{}
	for _, f := range scan.Folders {
		folders[absPath(f.Path)] = f
	}
	n := 0
	for _, p := range plans {
		for _, e := range p.entries {
			n++
			folderID := skillFolderID(folders, e.Folder)
			rel := filepath.Join(strconv.Itoa(n)+"-"+folderID, filepath.Base(e.Path))
			dst := filepath.Join(backupDir, rel)
			if err := copyBackupEntry(e.Path, dst); err != nil {
				return err
			}
			manifest.Entries = append(manifest.Entries, BackupEntry{Path: e.Path, Backup: dst,
				Kind: e.Kind, Target: e.Target, Hash: e.Hash})
		}
	}
	return nil
}

func skillFolderID(folders map[string]harness.SkillFolder, folder string) string {
	f, ok := folders[absPath(folder)]
	if !ok {
		return "folder"
	}
	if f.Own != "" {
		return string(f.Own)
	}
	if len(f.Readers) > 0 {
		return string(f.Readers[0])
	}
	return "folder"
}

func copyBackupEntry(src, dst string) error {
	fi, err := os.Lstat(src)
	if err != nil {
		return fmt.Errorf("backup %s: %w", src, err)
	}
	switch {
	case fi.Mode()&os.ModeSymlink != 0:
		target, err := os.Readlink(src)
		if err != nil {
			return fmt.Errorf("backup %s: %w", src, err)
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return fmt.Errorf("backup %s: %w", src, err)
		}
		if err := os.Symlink(target, dst); err != nil {
			return fmt.Errorf("backup %s: %w", src, err)
		}
		return nil
	case fi.IsDir():
		if err := os.MkdirAll(dst, 0o700); err != nil {
			return fmt.Errorf("backup %s: %w", src, err)
		}
		children, err := os.ReadDir(src)
		if err != nil {
			return fmt.Errorf("backup %s: %w", src, err)
		}
		for _, child := range children {
			if err := copyBackupEntry(filepath.Join(src, child.Name()), filepath.Join(dst, child.Name())); err != nil {
				return err
			}
		}
		return nil
	case fi.Mode().IsRegular():
		mode := os.FileMode(0o600)
		if fi.Mode().Perm()&0o111 != 0 {
			mode = 0o700
		}
		return copySkillFile(src, dst, mode)
	default:
		return fmt.Errorf("backup %s: unsupported file type", src)
	}
}

func writeSkillManifest(backupDir string, m *SkillBackup) error {
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return fmt.Errorf("encode skill backup: %w", err)
	}
	return writeFileMode(filepath.Join(backupDir, "manifest.json"), append(data, '\n'), 0o600)
}

func entryByPath(scan SkillScan) map[string]SkillEntry {
	out := map[string]SkillEntry{}
	for _, g := range scan.Groups {
		for _, e := range g.Entries {
			out[e.Path] = e
		}
	}
	return out
}

func changedReplacement(p *skillImportPlan, cur map[string]SkillEntry) string {
	for _, e := range p.entries {
		now, ok := cur[e.Path]
		if !ok || now.Kind != e.Kind || now.Hash != e.Hash {
			return fmt.Sprintf("%s changed after the scan; skipped", filepath.Base(e.Path))
		}
	}
	return ""
}

func hasImportedSpec(plans []*skillImportPlan) bool {
	for _, p := range plans {
		if p.step.Spec != nil && p.step.Action != ImportRemoveBroken && p.step.Action != ImportAdopt && p.step.Action != ImportLeave {
			return true
		}
	}
	return false
}

func (b *Bed) writeImportedSkills(plans []*skillImportPlan) (bool, bool, error) {
	cfgChanged, lockChanged := false, false
	store := b.SkillStore()
	for _, p := range plans {
		if p.step.Action == ImportAdopt || p.step.Action == ImportRemoveBroken || p.step.Action == ImportLeave || p.step.Spec == nil {
			continue
		}
		for _, c := range p.copies {
			if c.dir == "" || c.name == "" {
				continue
			}
			if err := store.replaceLocal(c.name, c.dir); err != nil {
				return cfgChanged, lockChanged, err
			}
		}
		changed, err := b.cfg.SetSkill(p.step.Name, *p.step.Spec)
		if err != nil {
			return cfgChanged, lockChanged, err
		}
		if changed {
			cfgChanged = true
		}
		e, _ := b.lock.Entry(p.step.Name)
		e.Skills = maps.Clone(e.Skills)
		if e.Skills == nil {
			e.Skills = map[string]LockSkill{}
		}
		for _, c := range p.copies {
			e.Skills[c.name] = LockSkill{SHA256: c.hash}
		}
		b.lock.Set(p.step.Name, e)
		lockChanged = true
	}
	return cfgChanged, lockChanged, nil
}

func (b *Bed) removeSkillEntries(ctx context.Context, plans []*skillImportPlan, scan SkillScan, backupDir string, manifest *SkillBackup) error {
	_ = ctx
	_ = manifest
	for _, p := range plans {
		if len(p.step.Replaces) == 0 {
			continue
		}
		for _, entry := range p.entries {
			if _, err := os.Lstat(entry.Path); errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err := os.RemoveAll(entry.Path); err != nil {
				return fmt.Errorf("remove %s: %w", entry.Path, err)
			}
		}
	}
	for _, folder := range scan.Folders {
		if folder.VendorOnly {
			continue
		}
		children, err := os.ReadDir(folder.Path)
		if err != nil || len(children) > 0 {
			continue
		}
		_ = os.Remove(folder.Path) // an empty skill folder
	}
	return nil
}

func importedToolNames(plans []*skillImportPlan) []string {
	seen := map[string]bool{}
	var out []string
	for _, p := range plans {
		switch p.step.Action {
		case ImportOwn, ImportCommand, ImportLocal, ImportVariant, ImportAdopt:
			if !seen[p.step.Name] {
				seen[p.step.Name] = true
				out = append(out, p.step.Name)
			}
		}
	}
	return out
}

func existingSkillPaths(folders []harness.SkillFolder) map[string]bool {
	out := map[string]bool{}
	for _, f := range folders {
		if f.VendorOnly {
			continue
		}
		children, err := os.ReadDir(f.Path)
		if err != nil {
			continue
		}
		for _, child := range children {
			out[filepath.Join(f.Path, child.Name())] = true
		}
	}
	return out
}

// restorePlacedSkills puts back records of other tools that a limited sync
// dropped.
func (b *Bed) restorePlacedSkills(ctx context.Context, before *harness.Placed) error {
	placed, save, err := b.openPlaced(ctx, false)
	if err != nil {
		return err
	}
	for _, rec := range before.Skills {
		if _, ok := placed.Skill(rec.Link); ok || !exists(rec.Link) {
			continue
		}
		placed.SetSkill(rec)
	}
	return save()
}

func linksCreatedSince(rep SyncReport, before map[string]bool) []string {
	seen := map[string]bool{}
	var out []string
	for _, r := range rep.Skills {
		for _, l := range r.Links {
			if before[l.Link] || seen[l.Link] {
				continue
			}
			seen[l.Link] = true
			out = append(out, l.Link)
		}
	}
	slices.Sort(out)
	return out
}

// SkillBackups gives the skill import backups, newest first.
func (b *Bed) SkillBackups(ctx context.Context) ([]SkillBackup, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	matches, err := filepath.Glob(filepath.Join(b.home.Backups(), "*", "skills", "manifest.json"))
	if err != nil {
		return nil, fmt.Errorf("read skill backups: %w", err)
	}
	var out []SkillBackup
	for _, path := range matches {
		data, err := os.ReadFile(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", path, err)
		}
		var m SkillBackup
		if err := json.Unmarshal(data, &m); err != nil {
			return nil, fmt.Errorf("read %s: %w", path, err)
		}
		if m.Stamp == "" {
			parts := strings.Split(filepath.ToSlash(path), "/")
			if len(parts) >= 3 {
				m.Stamp = parts[len(parts)-3]
			}
		}
		out = append(out, m)
	}
	slices.SortFunc(out, func(a, b SkillBackup) int {
		if c := b.At.Compare(a.At); c != 0 {
			return c
		}
		return strings.Compare(b.Stamp, a.Stamp)
	})
	return out, nil
}

// UndoSkills puts back the state before an import.
func (b *Bed) UndoSkills(ctx context.Context, stamp string, o UndoOptions) (SkillUndoReport, error) { //nolint:funlen,gocyclo // one row per part that undo puts back
	dry := o.DryRun || b.dryRun
	if !dry {
		if err := b.writable(); err != nil {
			return SkillUndoReport{}, err
		}
	}
	backups, err := b.SkillBackups(ctx)
	if err != nil {
		return SkillUndoReport{}, err
	}
	var backup *SkillBackup
	for i := range backups {
		if backups[i].Stamp == stamp {
			backup = &backups[i]
			break
		}
	}
	if backup == nil {
		return SkillUndoReport{}, fmt.Errorf("%w: backup %s", ErrNotFound, stamp)
	}
	rep := SkillUndoReport{Stamp: stamp, Restored: []string{}, Removed: []string{}}
	unlock := func() {}
	if !dry {
		unlock, err = b.beginWrite(ctx)
		if err != nil {
			return rep, err
		}
	}
	released := false
	defer func() {
		if !released {
			unlock()
		}
	}()
	placed, err := harness.LoadPlaced(b.home.Placed())
	if err != nil {
		return rep, err
	}
	placedChanged := false
	currentLockBytes, _ := os.ReadFile(b.lock.Path())
	oldLockBytes, _ := os.ReadFile(backup.Lock)
	afterNames := lockSkillNameSet(currentLockBytes)
	oldNames := lockSkillNameSet(oldLockBytes)
	for _, link := range backup.Links {
		rec, ok := placed.Skill(link)
		if !ok {
			continue
		}
		if !dry {
			if fi, err := os.Lstat(link); err == nil {
				if fi.Mode()&os.ModeSymlink != 0 || fi.Mode().IsRegular() || rec.Copy {
					if err := os.RemoveAll(link); err != nil {
						return rep, fmt.Errorf("remove %s: %w", link, err)
					}
				}
			}
		}
		placed.DropSkill(link)
		placedChanged = true
		rep.Removed = append(rep.Removed, link)
	}
	for _, e := range backup.Entries {
		if exists(e.Path) {
			rep.Skipped = append(rep.Skipped, fmt.Sprintf("%s: path is not empty", e.Path))
			continue
		}
		if _, err := os.Lstat(e.Backup); err != nil {
			rep.Skipped = append(rep.Skipped, fmt.Sprintf("%s: backup is missing", e.Path))
			continue
		}
		if !dry {
			if err := copyBackupEntry(e.Backup, e.Path); err != nil {
				return rep, err
			}
		}
		rep.Restored = append(rep.Restored, e.Path)
	}
	if err := b.restoreBackupFile(b.cfg.Path(), backup.Config, backup.ConfigAfter, "toolbed.yaml", "config", &rep, dry); err != nil {
		return rep, err
	}
	if err := b.restoreBackupFile(b.lock.Path(), backup.Lock, backup.LockAfter, "toolbed.lock", "lock", &rep, dry); err != nil {
		return rep, err
	}
	if !dry {
		if err := b.reload(); err != nil {
			return rep, err
		}
	}
	named := b.namedSkillNames()
	candidates := slices.Sorted(maps.Keys(afterNames))
	for _, name := range candidates {
		if oldNames[name] || named[name] {
			continue
		}
		store := b.SkillStore()
		if !store.Has(name) {
			continue
		}
		if !dry {
			if err := store.Remove(name, ""); err != nil {
				return rep, err
			}
		}
		rep.Removed = append(rep.Removed, store.Path(name))
	}
	if placedChanged && !dry {
		if err := placed.Save(); err != nil {
			return rep, err
		}
	}
	unlock()
	released = true
	if !dry {
		if _, err := b.ScanSkills(ctx, ScanOptions{Record: true}); err != nil {
			return rep, err
		}
	}
	return rep, nil
}

func (b *Bed) restoreBackupFile(path, backupPath, after, base, kind string, rep *SkillUndoReport, dry bool) error {
	cur, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("read %s: %w", path, err)
	}
	curHash := ""
	if err == nil {
		curHash = sha256HexText(cur)
	}
	if after != "" && curHash != after {
		rep.Skipped = append(rep.Skipped, fmt.Sprintf("%s changed after the import; the backup is %s", base, backupPath))
		return nil
	}
	data, berr := os.ReadFile(backupPath)
	if berr == nil {
		if !dry {
			if err := writeFile(path, data); err != nil {
				return err
			}
		}
	} else if errors.Is(berr, fs.ErrNotExist) {
		if !dry {
			if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("remove %s: %w", path, err)
			}
		}
	} else {
		return fmt.Errorf("read %s: %w", backupPath, berr)
	}
	if kind == "config" {
		rep.Config = true
	} else {
		rep.Lock = true
	}
	return nil
}

func lockSkillNameSet(data []byte) map[string]bool {
	out := map[string]bool{}
	if len(data) == 0 {
		return out
	}
	l := &Lock{}
	if l.decode(data, "lock") != nil {
		return out
	}
	for _, e := range l.Tools {
		for name := range e.Skills {
			out[name] = true
		}
	}
	return out
}

func (b *Bed) namedSkillNames() map[string]bool {
	out := map[string]bool{}
	for _, d := range b.Set().Tools() {
		if d.Spec.Skills == nil {
			continue
		}
		e, _ := b.lock.Entry(d.Name)
		for _, n := range declaredSkillNames(d, e) {
			out[n] = true
		}
		for _, v := range d.Spec.Skills.For {
			out[v] = true
			if base, _, ok := strings.Cut(v, "@"); ok && base != "" {
				out[base] = true
			}
		}
	}
	for _, e := range b.lock.Tools {
		for name := range e.Skills {
			out[name] = true
		}
	}
	return out
}

func fileHash(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return sha256HexText(data)
}

func sha256HexText(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
