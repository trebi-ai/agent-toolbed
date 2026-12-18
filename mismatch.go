package toolbed

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/trebi-ai/agent-toolbed/harness"
)

// Mismatch is a local copy whose version the version_match of its tool
// does not accept. Kept is true when pin --keep kept the locked version as
// a second copy. Since is the first time that a notice showed it.
type Mismatch struct {
	Tool    string    `json:"tool"`
	Locked  string    `json:"locked"`
	Local   string    `json:"local"`
	Manager string    `json:"manager,omitempty"`
	Path    string    `json:"path"`
	Kept    bool      `json:"kept,omitempty"`
	Since   time.Time `json:"since,omitzero"`
}

// NoticeKind names the kind of a notice.
type NoticeKind string

// The kinds of notice.
const (
	NoticeVersion    NoticeKind = "version"
	NoticeSkill      NoticeKind = "skill"
	NoticeRepoSkills NoticeKind = "repo_skills"
)

// Notice is one line about a mismatch for a shell or a session.
type Notice struct {
	ID   string     `json:"id"`
	Kind NoticeKind `json:"kind"`
	Tool string     `json:"tool"`
	Text string     `json:"text"`
}

// NoticeOptions configures Notices. With Once, each mismatch gives a notice
// only the first time. Now is the time of the call; zero is time.Now.
type NoticeOptions struct {
	Once bool
	Now  time.Time
}

// ID gives "<tool> <locked>→<local>". It is the same for one change on
// each call.
func (m Mismatch) ID() string { return fmt.Sprintf("%s %s→%s", m.Tool, m.Locked, m.Local) }

// Mismatches compares the local copy of each declared tool with its lock
// entry. It runs the owner lookup only for a copy whose file changed since
// the last call. A runtime that a folder pin in the work folder sets is no
// mismatch.
func (b *Bed) Mismatches(ctx context.Context) ([]Mismatch, error) {
	st, err := loadMachine(b.home.Machine())
	if err != nil {
		return nil, err
	}
	out, err := b.mismatches(ctx, st)
	if err != nil {
		return nil, err
	}
	return out, b.saveMachine(st)
}

// Notices gives one notice for each mismatch that is not kept, each skill
// whose fresh hash differs at the same tool version, and the untrusted or
// unplaced skills of the repository of WorkDir. It runs no command when no
// copy changed. With Once, it gives only the notices that no earlier call
// gave, and records them.
func (b *Bed) Notices(ctx context.Context, o NoticeOptions) ([]Notice, error) {
	st, err := loadMachine(b.home.Machine())
	if err != nil {
		return nil, err
	}
	mms, err := b.mismatches(ctx, st)
	if err != nil {
		return nil, err
	}
	now := o.Now
	if now.IsZero() {
		now = time.Now()
	}
	out := []Notice{}
	mismatched := map[string]bool{}
	for _, m := range mms {
		mismatched[m.Tool] = true
		if m.Kept || (o.Once && !st.see(m.ID(), now)) {
			continue
		}
		text := fmt.Sprintf("%s: %s is %s here, the lock says %s",
			b.name, m.Tool, m.Local, m.Locked)
		if b.skillChangedForTool(m.Tool, st) {
			text += " (the skill changed too)"
		}
		text += fmt.Sprintf(". Run: %s pin %s (or pin --keep)", b.name, m.Tool)
		out = append(out, Notice{ID: m.ID(), Kind: NoticeVersion, Tool: m.Tool, Text: text})
	}
	skillNotices, err := b.skillNotices(st, mismatched, o, now)
	if err != nil {
		return nil, err
	}
	out = append(out, skillNotices...)
	repo, err := b.repoSkillNotice(st, o, now)
	if err != nil {
		return nil, err
	}
	if repo != nil {
		out = append(out, *repo)
	}
	return out, b.saveMachine(st)
}

// skillChangedForTool is true when machine.json has a fresh skill hash of
// tool that differs from the lock.
func (b *Bed) skillChangedForTool(tool string, st *machineState) bool {
	e, _ := b.lock.Entry(tool)
	for _, name := range slices.Sorted(maps.Keys(st.Skills)) {
		s := st.Skills[name]
		if s.Tool != tool || s.Fresh == "" {
			continue
		}
		if s.Fresh != e.Skills[name].SHA256 {
			return true
		}
	}
	return false
}

// skillNotices gives one notice for each fresh skill hash whose tool
// version agrees with the lock.
func (b *Bed) skillNotices(st *machineState, mismatched map[string]bool, o NoticeOptions, now time.Time) ([]Notice, error) {
	var out []Notice
	declared := map[string]bool{}
	for _, d := range b.Set().Tools() {
		declared[d.Name] = true
	}
	for _, name := range slices.Sorted(maps.Keys(st.Skills)) {
		s := st.Skills[name]
		if s.Fresh == "" || mismatched[s.Tool] || !declared[s.Tool] {
			continue
		}
		e, ok := b.lock.Entry(s.Tool)
		if !ok {
			continue
		}
		locked := e.Skills[name].SHA256
		if locked == s.Fresh {
			continue
		}
		version := e.Version
		if version == "" {
			version = s.Version
		}
		id := fmt.Sprintf("%s skill %s %s→%s", s.Tool, name, locked, s.Fresh)
		if o.Once && !st.see(id, now) {
			continue
		}
		out = append(out, Notice{ID: id, Kind: NoticeSkill, Tool: s.Tool,
			Text: fmt.Sprintf("%s: the skill %s changed (same version %s). Run: %s diff %s --skill, then %s pin %s",
				b.name, name, version, b.name, s.Tool, b.name, s.Tool)})
	}
	return out, nil
}

// repoSkillNotice gives one notice when the repository of WorkDir asks for
// skills that are not trusted or not placed.
func (b *Bed) repoSkillNotice(st *machineState, o NoticeOptions, now time.Time) (*Notice, error) { //nolint:gocyclo // one branch per trust and link rule
	if b.repo == nil || b.repoPath == "" {
		return nil, nil
	}
	root := filepath.Dir(b.repoPath)
	decls := b.repoSkillDecls(root, b.repo)
	if len(decls) == 0 {
		return nil, nil
	}
	trust, err := LoadTrust(b.home.Trust())
	if err != nil {
		return nil, err
	}
	placed, err := harness.LoadPlaced(b.home.Placed())
	if err != nil {
		return nil, err
	}
	need := false
	for _, d := range decls {
		if !trust.Allows(root, d.Name, d.Source) {
			need = true
			break
		}
		found := false
		for _, ps := range placed.Skills {
			if samePath(ps.Project, root) && ps.Skill == d.Name && exists(ps.Link) {
				found = true
				break
			}
		}
		if !found {
			need = true
			break
		}
	}
	if !need {
		return nil, nil
	}
	var parts []string
	for _, d := range decls {
		parts = append(parts, d.Name+"\x00"+string(d.Source))
	}
	slices.Sort(parts)
	sum := sha256.Sum256([]byte(strings.Join(parts, "\n")))
	id := fmt.Sprintf("repo %s %s", root, hex.EncodeToString(sum[:]))
	if o.Once && !st.see(id, now) {
		return nil, nil
	}
	return &Notice{ID: id, Kind: NoticeRepoSkills,
		Text: fmt.Sprintf("%s: this repository asks for %d skill(s). Run: %s sync", b.name, len(decls), b.name)}, nil
}

func (b *Bed) mismatches(ctx context.Context, st *machineState) ([]Mismatch, error) {
	tools := b.Set().Tools()
	pins := b.runtimePins(tools)
	var out []Mismatch
	for _, d := range tools {
		e, ok := b.lock.Entry(d.Name)
		if !ok || e.Version == "" {
			continue
		}
		path := b.firstCopy(b.commands(d))
		if path == "" {
			continue
		}
		version, mgr, err := b.stampedVersion(ctx, st, d.Name, path)
		if err != nil {
			return nil, err
		}
		if m, ok := b.mismatchOf(d.Name, e, version, mgr, path, st); ok && pins[d.Name] == (folderPin{}) {
			out = append(out, m)
		}
	}
	return out, nil
}

// stampedVersion gives the version and the manager of a copy: from the
// stamp when the file did not change, else from the owner lookup.
func (b *Bed) stampedVersion(ctx context.Context, st *machineState, tool, path string) (string, string, error) {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", "", nil //nolint:nilerr // a copy that went away has no version
	}
	fi, err := os.Stat(real)
	if err != nil {
		return "", "", nil //nolint:nilerr // a copy that went away has no version
	}
	if !st.changed(tool, real, fi) {
		s := st.Links[tool]
		return s.Version, s.Manager, nil
	}
	ms, err := b.managers(ctx)
	if err != nil {
		return "", "", err
	}
	pk, err := b.owner(ctx, ms, path)
	if err != nil {
		return "", "", err
	}
	st.stamp(tool, real, fi, pk.Version, pk.Manager)
	return pk.Version, pk.Manager, nil
}

// mismatchOf compares a local version with the lock entry. ok is false
// when the version_match of the tool accepts it, or when it is not known.
func (b *Bed) mismatchOf(tool string, e LockEntry, local, mgr, path string, st *machineState) (Mismatch, bool) {
	if local == "" || e.Version == "" || b.accepts(tool, e.Version, local) {
		return Mismatch{}, false
	}
	m := Mismatch{Tool: tool, Locked: e.Version, Local: local, Manager: mgr, Path: path, Kept: st.Kept[tool] == e.Version}
	m.Since = st.Seen[m.ID()]
	return m, true
}

// markMismatch sets the lock version of a row, and its mismatch when the
// copy is present and no folder pin sets the runtime.
func (b *Bed) markMismatch(row *Row, st *machineState, pins map[string]folderPin) {
	e, locked := b.lock.Entry(row.Name)
	row.Locked = e.Version
	m, ok := b.mismatchOf(row.Name, e, row.Version, row.InstalledBy, row.Path, st)
	if !ok || !locked || row.Status != StatusPresent || pins[row.Name] != (folderPin{}) {
		return
	}
	row.Mismatch, row.Status = &m, StatusMismatch
	if m.Kept {
		row.Status = StatusTwoCopies
	}
}

// runtimePins reads the folder pins of the work folder when a tool is a
// runtime. It reads no file for other tools.
func (b *Bed) runtimePins(tools []Declared) map[string]folderPin {
	if !slices.ContainsFunc(tools, func(d Declared) bool { return isRuntime(d.Name) }) {
		return nil
	}
	return b.folderPins(b.workDir)
}

// accepts is true when the version_match of the tool accepts local.
func (b *Bed) accepts(tool, locked, local string) bool {
	return b.matchOf(tool).Accepts(ParseVersion(locked), ParseVersion(local))
}

// matchOf gives the version_match of the tool entry, else of the config.
func (b *Bed) matchOf(tool string) Match {
	if d, ok := b.Set().Lookup(tool); ok && d.Spec.VersionMatch != "" {
		return d.Spec.VersionMatch
	}
	return b.cfg.VersionMatch
}

// firstCopy gives the first copy of the commands on PATH, except in
// <home>/bin. It only reads the folders of PATH.
func (b *Bed) firstCopy(commands []string) string {
	for _, c := range commands {
		if paths := b.env.FindAll(c, b.home.Bin()); len(paths) > 0 {
			return paths[0]
		}
	}
	return ""
}

// saveMachine writes the machine state, except in a dry run.
func (b *Bed) saveMachine(st *machineState) error {
	if b.dryRun {
		return nil
	}
	return st.save()
}
