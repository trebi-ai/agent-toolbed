package toolbed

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
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/trebi-ai/agent-toolbed/harness"
	"github.com/trebi-ai/agent-toolbed/internal/fileedit"
)

// InstructionSpec is the instructions entry of the user file: the source of
// the one copy, and the harnesses that link to it. The source is own, a
// local file, or a git file. Only the user file counts: an include and a
// product layer cannot set it.
type InstructionSpec struct {
	From      SkillSource  `json:"from"`
	Harnesses []harness.ID `json:"harnesses,omitempty"`
}

// InstructionCopy is the one copy of the global instructions in the home.
type InstructionCopy struct {
	path     string
	userHome string
}

// InstructionsStatus is the state of the global instructions: the source,
// the one copy, its hash, and one row for each harness.
type InstructionsStatus struct {
	Source SkillSource               `json:"source,omitempty"`
	Copy   string                    `json:"copy"`
	Hash   string                    `json:"hash,omitempty"`
	Files  []harness.InstructionFile `json:"files"`
	Notes  []string                  `json:"notes,omitempty"`
}

// InstructionDiff is the text change of one harness file from the one copy.
// Before is the one copy, After is the harness file.
type InstructionDiff struct {
	Harness harness.ID               `json:"harness"`
	Path    string                   `json:"path"`
	State   harness.InstructionState `json:"state"`
	Before  []byte                   `json:"before"`
	After   []byte                   `json:"after"`
}

// ImportInstructionsOptions configures ImportInstructions.
type ImportInstructionsOptions struct {
	DryRun bool
	Now    time.Time
}

// InstructionImportReport is the result of ImportInstructions and of
// SetInstructions. From is the harness file that becomes the one copy.
// Backup is the folder that holds the config and the old copy before the
// change. Sync holds the changes of the instruction step of sync.
type InstructionImportReport struct {
	Harness harness.ID                  `json:"harness"`
	From    string                      `json:"from"`
	Copy    string                      `json:"copy"`
	Backup  string                      `json:"backup,omitempty"`
	Config  *Change                     `json:"config,omitempty"`
	Sync    []harness.InstructionChange `json:"sync,omitempty"`
}

// SetInstructionsOptions configures SetInstructions.
type SetInstructionsOptions struct {
	DryRun bool
}

// instructionStamp is the format of the folder of one instructions backup.
const instructionStamp = "20060102-150405"

// UnmarshalYAML takes a source, or a mapping with from and harnesses.
func (s *InstructionSpec) UnmarshalYAML(n *yaml.Node) error {
	var out InstructionSpec
	switch n.Kind {
	case yaml.ScalarNode:
		out.From = SkillSource(n.Value)
	case yaml.MappingNode:
		if err := decodeInstructionFields(n, &out); err != nil {
			return err
		}
	default:
		return skillErr(n.Line, "instructions: use a source or a mapping")
	}
	if err := out.validateAt(n.Line); err != nil {
		return err
	}
	*s = out
	return nil
}

// validate gives an error for a spec that does not validate.
func (s InstructionSpec) validate() error { return s.validateAt(0) }

func (s InstructionSpec) validateAt(line int) error {
	use := "instructions: from %q: use own, local:<path> or github:<owner>/<repo>[/<path>][@<ref>]"
	switch {
	case s.From == "":
		return skillErr(line, "instructions: set from")
	case s.From.Kind() == SkillSet:
		return skillErr(line, use, s.From)
	case s.From.Kind() != SkillOwn:
		if _, err := ParseSkillSource(string(s.From)); err != nil {
			return skillErr(line, use, s.From)
		}
	}
	for _, id := range s.Harnesses {
		if _, err := harness.ParseID(string(id)); err != nil {
			return skillErr(line, "instructions: harnesses: %v", err)
		}
	}
	return nil
}

// node gives the YAML node of the spec: the source, or a mapping with from
// and harnesses.
func (s InstructionSpec) node() *yaml.Node {
	if len(s.Harnesses) == 0 {
		return scalar(string(s.From))
	}
	ids := make([]string, len(s.Harnesses))
	for i, id := range s.Harnesses {
		ids[i] = string(id)
	}
	m := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Style: yaml.FlowStyle}
	m.Content = append(m.Content, scalar("from"), scalar(string(s.From)), scalar("harnesses"), stringSeq(ids))
	return m
}

// Path gives the file of the one copy.
func (c InstructionCopy) Path() string { return c.path }

// Read gives the bytes of the one copy, through a link. A missing copy gives
// an error that matches fs.ErrNotExist.
func (c InstructionCopy) Read() ([]byte, error) {
	data, err := os.ReadFile(c.path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", c.path, err)
	}
	return data, nil
}

// Hash gives the sha256 of the bytes of the one copy.
func (c InstructionCopy) Hash() (string, error) {
	data, err := c.Read()
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

// Write writes data to the one copy through a temporary file and a rename.
// A new copy has mode 0600. It copies the old copy to a file below backups
// first, and gives the path of that backup. A link at the path becomes a
// plain file.
func (c InstructionCopy) Write(data []byte, backups string) (string, error) {
	ed, err := c.editor(backups).Put(c.path, data)
	return ed.Backup, err
}

// LinkTo makes the one copy a link to src. It copies a plain copy to a file
// below backups first, and gives the path of that backup. A link to src
// stays as it is.
func (c InstructionCopy) LinkTo(src, backups string) (string, error) {
	if t, ok := readLinkTarget(c.path); ok && samePath(t, src) {
		return "", nil
	}
	ed, err := c.editor(backups).Link(c.path, absPath(src))
	return ed.Backup, err
}

func (c InstructionCopy) editor(backups string) *fileedit.Editor {
	return fileedit.NewEditor(backups, c.userHome, nil)
}

// InstructionCopy gives the one copy of the global instructions.
func (b *Bed) InstructionCopy() InstructionCopy {
	return InstructionCopy{path: b.home.Instructions(), userHome: b.env.Home}
}

// Instructions gives the source of the global instructions, the one copy,
// its hash, and one row for each installed harness and each listed harness.
// With no instructions entry, no row is a target and Notes says "not
// managed".
func (b *Bed) Instructions(ctx context.Context) (InstructionsStatus, error) {
	_ = ctx
	st := InstructionsStatus{Copy: b.home.Instructions(), Files: []harness.InstructionFile{}}
	placed, err := harness.LoadPlaced(b.home.Placed())
	if err != nil {
		return st, err
	}
	if st.Hash, err = b.InstructionCopy().Hash(); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return st, err
	}
	spec := b.cfg.Instructions
	var targets []harness.ID
	if spec != nil {
		st.Source = spec.From
		targets = instructionTargets(b.Facts(), *spec, nil)
		if st.Hash == "" {
			st.Notes = append(st.Notes, b.noCopyNote(*spec))
		}
	} else {
		st.Notes = append(st.Notes, "not managed")
	}
	if st.Files, err = b.instructionPlacer(placed, true, st.Copy).Status(instructionIDs(b.Facts(), spec), targets); err != nil {
		return st, err
	}
	for i := range st.Files {
		// A row that is not installed is a listed harness that is not on
		// this machine.
		if f := &st.Files[i]; f.Note == "" && !f.Installed {
			f.Note = "not installed"
		}
	}
	return st, nil
}

// InstructionDiff gives one entry for each harness file with other text
// than the one copy. With id set, it gives only that harness: an empty list
// when the file does not differ.
func (b *Bed) InstructionDiff(ctx context.Context, id harness.ID) ([]InstructionDiff, error) {
	_ = ctx
	before, err := b.InstructionCopy().Read()
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: the one copy of the instructions is missing; run `%s instructions import <harness>`",
			ErrNotFound, b.name)
	}
	if err != nil {
		return nil, err
	}
	ids := b.Facts().InstalledIDs()
	if id != "" {
		if _, err := harness.ParseID(string(id)); err != nil {
			return nil, err
		}
		ids = []harness.ID{id}
	}
	placed, err := harness.LoadPlaced(b.home.Placed())
	if err != nil {
		return nil, err
	}
	files, err := b.instructionPlacer(placed, true, b.home.Instructions()).Status(ids, nil)
	if err != nil {
		return nil, err
	}
	var out []InstructionDiff
	for _, f := range files {
		if f.State != harness.InstructionDiffers {
			continue
		}
		after, err := os.ReadFile(f.Path)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", f.Path, err)
		}
		out = append(out, InstructionDiff{Harness: f.Harness, Path: f.Path, State: f.State, Before: before, After: after})
	}
	return out, nil
}

// ImportInstructions adopts the global instruction file of a harness as the
// one copy. It asks before it writes. It backs up the config and the old
// copy under <home>/backups/<time>/instructions/, writes the text as the one
// copy, sets instructions to own when the user file has no entry, and runs
// the instruction step of sync: each harness file with the same text
// becomes a link. A dry run gives the report and writes nothing.
func (b *Bed) ImportInstructions(ctx context.Context, id harness.ID, o ImportInstructionsOptions) (InstructionImportReport, error) {
	dry := o.DryRun || b.dryRun
	if !dry {
		if err := b.writable(); err != nil {
			return InstructionImportReport{}, err
		}
	}
	path, data, err := b.instructionSourceFile(id)
	if err != nil {
		return InstructionImportReport{}, err
	}
	now := o.Now
	if now.IsZero() {
		now = time.Now()
	}
	// The backup holds the config when the user file has no entry, and the
	// old copy when there is one.
	rep := InstructionImportReport{Harness: id, From: path, Copy: b.home.Instructions()}
	if (b.cfg.Instructions == nil && exists(b.cfg.Path())) || exists(b.home.Instructions()) {
		rep.Backup = filepath.Join(b.home.Backups(), now.Format(instructionStamp), "instructions")
	}
	if dry {
		err = b.planImportInstructions(ctx, &rep)
		return rep, err
	}
	ok, err := b.confirm(ctx, Question{Kind: AskApplyPlan, Subject: "instructions",
		Text: fmt.Sprintf("Adopt %s as the one copy of the instructions?", b.tilde(path)),
		Detail: []string{
			fmt.Sprintf("%d bytes. The global instruction file of each target harness becomes a link to the one copy.", len(data)),
		}})
	if err != nil {
		return rep, err
	}
	if !ok {
		return rep, ErrCanceled
	}
	return rep, b.applyImportInstructions(ctx, data, rep.Backup, &rep)
}

// SetInstructions writes the instructions entry to the user file with a
// backup of the config, then runs the instruction step of sync. A spec with
// no source removes the entry, and sync then turns each link back into a
// plain file. The lock entry of the instructions starts again, so a git
// source locks its ref again. A dry run gives the report and writes nothing.
func (b *Bed) SetInstructions(ctx context.Context, spec InstructionSpec, o SetInstructionsOptions) (InstructionImportReport, error) {
	dry := o.DryRun || b.dryRun
	if !dry {
		if err := b.writable(); err != nil {
			return InstructionImportReport{}, err
		}
	}
	if spec.From != "" || len(spec.Harnesses) > 0 {
		if err := spec.validate(); err != nil {
			return InstructionImportReport{}, fmt.Errorf("%w: %s", ErrInvalid, detail(err))
		}
	}
	rep := InstructionImportReport{Copy: b.home.Instructions()}
	var err error
	if dry {
		rep.Config, err = b.setInstructions(spec)
	} else {
		rep.Config, err = b.writeInstructions(ctx, spec, &rep)
	}
	if err != nil {
		return rep, err
	}
	srep := SyncReport{}
	err = b.syncInstructions(ctx, SyncOptions{DryRun: o.DryRun}, &srep)
	rep.Sync = srep.Instructions
	return rep, err
}

// instructionPlacer makes the placer of the one copy at copyPath. With dry
// it plans only.
func (b *Bed) instructionPlacer(placed *harness.Placed, dry bool, copyPath string) *harness.InstructionPlacer {
	return harness.NewInstructionPlacer(harness.InstructionPlacerOptions{Facts: b.Facts(), Placed: placed,
		Copy: copyPath, Backups: b.home.Backups(), UserHome: b.env.Home, DryRun: dry})
}

// noCopyNote is the note for a missing one copy.
func (b *Bed) noCopyNote(spec InstructionSpec) string {
	if spec.From.Kind() == SkillGitHub {
		return fmt.Sprintf("no copy; run `%s sync` to fetch the source", b.name)
	}
	return fmt.Sprintf("no copy; run `%s instructions import <harness>`", b.name)
}

// instructionSourceFile reads the global instruction file of a harness for
// an import. The source must be own: an import cannot replace a local or a
// git source.
func (b *Bed) instructionSourceFile(id harness.ID) (string, []byte, error) {
	path, ok := b.Facts().InstructionPath(id)
	if !ok {
		return "", nil, fmt.Errorf("%w: %s has no global instruction file", ErrInvalid, id)
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil, fmt.Errorf("%w: %s has no file %s", ErrNotFound, id, path)
	}
	if err != nil {
		return "", nil, fmt.Errorf("read %s: %w", path, err)
	}
	if spec := b.cfg.Instructions; spec != nil && spec.From != SkillSource(SkillOwn) {
		return "", nil, fmt.Errorf("%w: instructions: from is %s; an import needs own", ErrInvalid, spec.From)
	}
	return path, data, nil
}

// planImportInstructions plans an import for a dry run: the config change,
// and the links. The adopted file is in place of the one copy, which is not
// written.
func (b *Bed) planImportInstructions(ctx context.Context, rep *InstructionImportReport) error {
	var err error
	if rep.Config, err = b.setOwnInstructions(); err != nil {
		return err
	}
	placed, err := harness.LoadPlaced(b.home.Placed())
	if err != nil {
		return err
	}
	rep.Sync, err = b.applyInstructions(ctx, SyncOptions{}, true, placed, b.cfg.Instructions, rep.From)
	return err
}

// applyImportInstructions makes the backup, writes the one copy and the
// config, then runs the instruction step of sync.
func (b *Bed) applyImportInstructions(ctx context.Context, data []byte, backup string, rep *InstructionImportReport) error {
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
	if _, err := b.backupInstructionFiles(backup, true); err != nil {
		return err
	}
	if err := writeFileMode(b.home.Instructions(), data, 0o600); err != nil {
		return err
	}
	if rep.Config, err = b.setOwnInstructions(); err != nil {
		return err
	}
	if rep.Config != nil && rep.Config.Changed {
		if err := b.cfg.Save(); err != nil {
			return err
		}
	}
	unlock()
	released = true
	srep := SyncReport{}
	err = b.syncInstructions(ctx, SyncOptions{}, &srep)
	rep.Sync = srep.Instructions
	return err
}

// setOwnInstructions sets the instructions entry to own when the user file
// has no entry. It gives the change, or nil when the entry is there.
func (b *Bed) setOwnInstructions() (*Change, error) {
	if b.cfg.Instructions != nil {
		return nil, nil
	}
	return b.setInstructions(InstructionSpec{From: SkillSource(SkillOwn)})
}

// setInstructions edits the instructions entry in memory and gives the
// change. The caller saves the config.
func (b *Bed) setInstructions(spec InstructionSpec) (*Change, error) {
	ch := Change{File: b.cfg.Path()}
	ch.Before, _ = b.cfg.Bytes() // Bytes never fails
	changed, err := b.cfg.SetInstructions(spec)
	if err != nil {
		return &ch, err
	}
	ch.After, _ = b.cfg.Bytes() // Bytes never fails
	ch.Changed = changed
	return &ch, nil
}

// writeInstructions backs up the config, writes the instructions entry, and
// removes the lock entry of the instructions.
func (b *Bed) writeInstructions(ctx context.Context, spec InstructionSpec, rep *InstructionImportReport) (*Change, error) {
	unlock, err := b.beginWrite(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	ch, err := b.setInstructions(spec)
	if err != nil {
		return ch, err
	}
	if ch.Changed {
		dir := filepath.Join(b.home.Backups(), time.Now().Format(instructionStamp), "instructions")
		backed, err := b.backupInstructionFiles(dir, false)
		if err != nil {
			return ch, err
		}
		if backed {
			rep.Backup = dir
		}
		if err := b.cfg.Save(); err != nil {
			return ch, err
		}
	}
	if b.lock.Instructions != nil {
		b.lock.Instructions = nil
		if err := b.lock.Save(); err != nil {
			return ch, err
		}
	}
	return ch, nil
}

// backupInstructionFiles copies the config to dir, and with copy the old
// copy of the instructions. It gives false when there was no file to copy.
func (b *Bed) backupInstructionFiles(dir string, copy bool) (bool, error) {
	files := []struct{ src, name string }{{b.cfg.Path(), "toolbed.yaml"}}
	if copy {
		files = append(files, struct{ src, name string }{b.home.Instructions(), "AGENTS.md"})
	}
	var backed bool
	for _, f := range files {
		data, err := os.ReadFile(f.src)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return false, fmt.Errorf("read %s: %w", f.src, err)
		}
		if !backed {
			if err := os.MkdirAll(dir, 0o700); err != nil {
				return false, fmt.Errorf("make %s: %w", dir, err)
			}
			backed = true
		}
		if err := writeFileMode(filepath.Join(dir, f.name), data, 0o600); err != nil {
			return true, err
		}
	}
	return backed, nil
}

// syncInstructions is the instruction step of sync. With no entry, it turns
// each recorded link back into a plain file. Else it gets the source into
// the one copy, links the file of each target harness, and releases the
// other records. A file with other text stays. A dry run plans only.
func (b *Bed) syncInstructions(ctx context.Context, o SyncOptions, rep *SyncReport) error {
	dry := o.DryRun || b.dryRun
	spec := b.cfg.Instructions
	if spec == nil {
		changes, err := b.placeInstructions(ctx, o, dry, nil)
		b.recordInstructions(rep, changes)
		return err
	}
	b.noteListedHarnesses(*spec, rep)
	ok, err := b.syncInstructionSource(ctx, *spec, dry, rep)
	if err != nil || !ok {
		return err
	}
	changes, err := b.placeInstructions(ctx, o, dry, spec)
	b.recordInstructions(rep, changes)
	for _, ch := range changes {
		if ch.Action == harness.InstructionLeave {
			b.noteInstructions(rep, fmt.Sprintf("%s has other text than the one copy; run `%s instructions diff %s` to see it",
				b.tilde(ch.Path), b.name, ch.Harness))
		}
	}
	return err
}

// noteListedHarnesses notes each listed harness that cannot get a link.
func (b *Bed) noteListedHarnesses(spec InstructionSpec, rep *SyncReport) {
	facts := b.Facts()
	for _, id := range spec.Harnesses {
		switch _, ok := facts.InstructionPath(id); {
		case !ok:
			b.noteInstructions(rep, fmt.Sprintf("%s is in instructions: harnesses, but it has no global instruction file", id))
		case !facts.Installed(id):
			b.noteInstructions(rep, fmt.Sprintf("%s is in instructions: harnesses, but it is not on this machine", id))
		}
	}
}

// syncInstructionSource gets the source of the instructions into the one
// copy. It gives false with a note when there is no copy to link. Only a
// git source keeps a lock entry.
func (b *Bed) syncInstructionSource(ctx context.Context, spec InstructionSpec, dry bool, rep *SyncReport) (bool, error) {
	switch spec.From.Kind() {
	case SkillGitHub:
		return b.syncGitHubInstructions(ctx, spec.From, dry, rep)
	case SkillLocal:
		return b.linkInstructionSource(ctx, spec.From, dry, rep)
	case SkillOwn:
		return b.ownInstructionSource(ctx, dry, rep)
	}
	return false, fmt.Errorf("%w: instructions: from %q: use own, local:<path> or github:<owner>/<repo>[/<path>][@<ref>]",
		ErrInvalid, spec.From)
}

// ownInstructionSource needs the one copy. A missing copy is a note that
// says how to make one.
func (b *Bed) ownInstructionSource(ctx context.Context, dry bool, rep *SyncReport) (bool, error) {
	if err := b.clearLockInstructions(ctx, dry); err != nil {
		return false, err
	}
	return b.hasInstructionCopy(rep, b.noCopyNote(InstructionSpec{From: SkillSource(SkillOwn)}))
}

// linkInstructionSource makes the one copy a link to the local file of the
// source. A missing local file is an error that names the source. A dry run
// plans with the copy that is here.
func (b *Bed) linkInstructionSource(ctx context.Context, from SkillSource, dry bool, rep *SyncReport) (bool, error) {
	if err := b.clearLockInstructions(ctx, dry); err != nil {
		return false, err
	}
	src, ok := from.Local(b.env.Home, filepath.Dir(b.cfg.Path()))
	if !ok {
		return false, fmt.Errorf("%w: instructions: from %q", ErrInvalid, from)
	}
	if _, err := os.Stat(src); err != nil {
		return false, fmt.Errorf("instructions: from %s: %w", from, err)
	}
	if dry {
		return b.hasInstructionCopy(rep, "dry run: sync makes the one copy a link to the local file")
	}
	if _, err := b.InstructionCopy().LinkTo(src, b.home.Backups()); err != nil {
		return false, fmt.Errorf("instructions: from %s: %w", from, err)
	}
	return true, nil
}

// clearLockInstructions removes the lock entry that a former git source
// left. It does nothing when there is none, or in a dry run.
func (b *Bed) clearLockInstructions(ctx context.Context, dry bool) error {
	if dry || b.lock.Instructions == nil {
		return nil
	}
	unlock, err := b.beginWrite(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	b.lock.Instructions = nil
	return b.lock.Save()
}

// syncGitHubInstructions fetches the file of a git source into the one copy
// and keeps its hash and commit in the lock. A dry run plans with the copy
// that is here.
func (b *Bed) syncGitHubInstructions(ctx context.Context, from SkillSource, dry bool, rep *SyncReport) (bool, error) {
	owner, repo, file, ref, ok := from.GitHub()
	if !ok {
		return false, fmt.Errorf("%w: instructions: from %q", ErrInvalid, from)
	}
	if dry {
		return b.hasInstructionCopy(rep, "dry run: sync fetches the git source into the one copy")
	}
	unlock, err := b.beginWrite(ctx)
	if err != nil {
		return false, err
	}
	defer unlock()
	g := gitHub{api: b.githubAPI, http: b.http, token: b.getenvValue("GITHUB_TOKEN")}
	data, commit, err := b.fetchInstructions(ctx, g, owner, repo, file, ref)
	if err != nil {
		return false, fmt.Errorf("instructions: from %s: %w", from, err)
	}
	return b.storeGitHubInstructions(data, commit, rep)
}

// fetchInstructions fetches the file at the locked commit, or at ref when
// the lock has no commit.
func (b *Bed) fetchInstructions(ctx context.Context, g gitHub, owner, repo, file, ref string) ([]byte, string, error) {
	commit := ""
	if lock := b.lock.Instructions; lock != nil {
		commit = lock.Commit
	}
	var err error
	if commit == "" {
		if commit, err = g.Commit(ctx, owner, repo, ref); err != nil {
			return nil, "", err
		}
	}
	data, err := g.FetchFile(ctx, owner, repo, commit, file)
	return data, commit, err
}

// storeGitHubInstructions writes the fetched file into the one copy and
// keeps its hash and commit in the lock. A copy with other text than the
// lock stays and gives a note.
func (b *Bed) storeGitHubInstructions(data []byte, commit string, rep *SyncReport) (bool, error) {
	lock := b.lock.Instructions
	fresh := "sha256:" + sha256HexText(data)
	if lock != nil && lock.SHA256 != fresh {
		return false, fmt.Errorf("instructions: the fetched hash %s differs from the lock %s at commit %s",
			fresh, lock.SHA256, commit)
	}
	old, err := b.InstructionCopy().Read()
	hasCopy := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	if hasCopy && lock != nil && "sha256:"+sha256HexText(old) != lock.SHA256 {
		b.noteInstructions(rep, fmt.Sprintf("the one copy differs from the lock %s; it stays", lock.SHA256))
		return true, nil
	}
	if hasCopy && lock != nil {
		return true, nil
	}
	backup, err := b.InstructionCopy().Write(data, b.home.Backups())
	if err != nil {
		return false, fmt.Errorf("instructions: %w", err)
	}
	if lock != nil {
		b.noteInstructions(rep, "the one copy was missing; sync wrote it again from commit "+commit)
		return true, nil
	}
	if backup != "" {
		b.noteInstructions(rep, fmt.Sprintf("the one copy now comes from the git source; the old copy is in %s", b.tilde(backup)))
	}
	b.lock.Instructions = &LockSkill{SHA256: fresh, Commit: commit}
	rep.LockChanged = true
	return true, b.lock.Save()
}

// hasInstructionCopy is true when the one copy is there. A missing copy
// gives the note and false.
func (b *Bed) hasInstructionCopy(rep *SyncReport, missing string) (bool, error) {
	_, err := b.InstructionCopy().Read()
	if err == nil {
		return true, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	b.noteInstructions(rep, missing)
	return false, nil
}

// placeInstructions is the placement of the instruction step. With a spec,
// it links the file of each target harness to the one copy and releases the
// other records. With no spec, it releases each record. A dry run reads the
// record and saves nothing.
func (b *Bed) placeInstructions(ctx context.Context, o SyncOptions, dry bool, spec *InstructionSpec) ([]harness.InstructionChange, error) {
	var placed *harness.Placed
	var save func() error
	var err error
	if dry {
		if placed, err = harness.LoadPlaced(b.home.Placed()); err != nil {
			return nil, err
		}
		save = func() error { return nil }
	} else {
		if spec == nil {
			// With no entry, nothing changes when no record is there.
			if current, err := harness.LoadPlaced(b.home.Placed()); err != nil || len(current.Instructions) == 0 {
				return nil, err
			}
		}
		if placed, save, err = b.openPlaced(ctx, false); err != nil {
			return nil, err
		}
	}
	finished := false
	defer func() {
		if !finished {
			_ = save() // release the lock
		}
	}()
	changes, perr := b.applyInstructions(ctx, o, dry, placed, spec, b.home.Instructions())
	if err := save(); err != nil {
		finished = true
		return changes, errors.Join(perr, err)
	}
	finished = true
	return changes, perr
}

// applyInstructions runs the placer: with a spec it links the targets and
// releases the other records, with no spec it releases each record.
func (b *Bed) applyInstructions(ctx context.Context, o SyncOptions, dry bool, placed *harness.Placed,
	spec *InstructionSpec, copyPath string) ([]harness.InstructionChange, error) {
	placer := b.instructionPlacer(placed, dry, copyPath)
	if spec == nil {
		return placer.Release(ctx, nil)
	}
	facts := b.Facts()
	targets := instructionTargets(facts, *spec, o.Harnesses)
	files, err := placer.Status(instructionIDs(facts, spec), targets)
	if err != nil {
		return nil, err
	}
	changes, aerr := placer.Apply(ctx, files)
	released, rerr := placer.Release(ctx, targets)
	return append(changes, released...), errors.Join(aerr, rerr)
}

// recordInstructions adds the changes to the report and emits one event for
// each change. A failed change is also a note.
func (b *Bed) recordInstructions(rep *SyncReport, changes []harness.InstructionChange) {
	for _, ch := range changes {
		rep.Instructions = append(rep.Instructions, ch)
		errText := ""
		if ch.Err != nil {
			errText = ch.Err.Error()
			b.noteInstructions(rep, "instructions "+string(ch.Harness)+": "+errText)
		}
		b.emit(Event{Kind: EventInstructionPlaced, Command: "sync", Part: PartInstructions, Harness: ch.Harness,
			Text: fmt.Sprintf("instructions %s: %s %s", ch.Harness, ch.Action, ch.Path), Err: errText})
	}
}

// noteInstructions adds a note to the report and emits it.
func (b *Bed) noteInstructions(rep *SyncReport, note string) {
	rep.InstructionNotes = append(rep.InstructionNotes, note)
	b.emit(Event{Kind: EventNote, Command: "sync", Part: PartInstructions, Text: note})
}

// checkInstructions reports the state of the global instructions for doctor.
func (b *Bed) checkInstructions(ctx context.Context) ([]Finding, error) {
	out := b.otherInstructionLayers()
	if b.cfg.Instructions == nil {
		return append(out, Finding{Level: LevelOK, Text: "not managed"}), nil
	}
	st, err := b.Instructions(ctx)
	if err != nil {
		return nil, err
	}
	linked, targets := 0, 0
	for _, f := range st.Files {
		if f.Target {
			targets++
			if f.State == harness.InstructionLinked {
				linked++
			}
		}
		out = append(out, b.instructionFindings(f)...)
	}
	if st.Hash == "" {
		out = append(out, Finding{Subject: b.tilde(st.Copy), Level: LevelNote, Text: "the one copy of the instructions is missing",
			Fix: b.noCopyFix(b.cfg.Instructions.From)})
	}
	return append(out, Finding{Level: LevelOK, Text: fmt.Sprintf("%d of %d harnesses linked", linked, targets)}), nil
}

// instructionFindings gives the findings of one row: a file with other text,
// and a listed harness with no global instruction file.
func (b *Bed) instructionFindings(f harness.InstructionFile) []Finding {
	switch f.State {
	case harness.InstructionDiffers:
		return []Finding{{Subject: b.tilde(f.Path), Level: LevelNote,
			Text: "the file has other text than the one copy; it stays",
			Fix:  fmt.Sprintf("%s instructions diff %s", b.name, f.Harness)}}
	case harness.InstructionUnsupported:
		if slices.Contains(b.cfg.Instructions.Harnesses, f.Harness) {
			return []Finding{{Subject: string(f.Harness), Level: LevelNote,
				Text: "it is in instructions: harnesses, but it has no global instruction file"}}
		}
	}
	return nil
}

// noCopyFix is the command that makes the one copy for a source.
func (b *Bed) noCopyFix(from SkillSource) string {
	if from.Kind() == SkillGitHub {
		return b.name + " sync"
	}
	return fmt.Sprintf("%s instructions import <harness>", b.name)
}

// otherInstructionLayers gives a note for each include and product layer
// that sets instructions. Only the user file counts.
func (b *Bed) otherInstructionLayers() []Finding {
	var out []Finding
	for _, l := range append(slices.Clone(b.yoursIncludes), b.products...) {
		c, err := LoadConfig(l.Path)
		if err != nil || c.Instructions == nil {
			continue // a missing or bad include is a finding of the includes
		}
		out = append(out, Finding{Subject: b.tilde(l.Path), Level: LevelNote,
			Text: "instructions: has no effect here; only the user file counts"})
	}
	return out
}

// releaseInstructions turns each recorded link back into a plain file for
// uninstall, so that each harness keeps its instructions. The file of each
// release stays on the machine.
func (b *Bed) releaseInstructions(ctx context.Context, dry bool, rep *UninstallReport) error {
	changes, err := b.placeInstructions(ctx, SyncOptions{}, dry, nil)
	for _, ch := range changes {
		if ch.Action == harness.InstructionRelease {
			rep.Kept = append(rep.Kept, ch.Path)
		}
	}
	return err
}

func decodeInstructionFields(n *yaml.Node, out *InstructionSpec) error {
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		switch k.Value {
		case "from":
			if v.Kind != yaml.ScalarNode {
				return skillErr(k.Line, "instructions: from must be a source")
			}
			out.From = SkillSource(v.Value)
		case "harnesses":
			ids, err := decodeHarnessIDs(v)
			if err != nil {
				return skillErr(k.Line, "instructions: harnesses: %v", err)
			}
			out.Harnesses = ids
		default:
			return skillErr(k.Line, "instructions: unknown key %q", k.Value)
		}
	}
	return nil
}

// instructionIDs gives the installed harnesses and the listed harnesses, in
// the order of the harnesses.
func instructionIDs(facts harness.Facts, spec *InstructionSpec) []harness.ID {
	var out []harness.ID
	for _, id := range harness.IDs() {
		if facts.Installed(id) || (spec != nil && slices.Contains(spec.Harnesses, id)) {
			out = append(out, id)
		}
	}
	return out
}

// instructionTargets gives the harnesses whose instruction file sync links:
// the listed harnesses, else each installed harness with a global
// instruction file. A filter limits them. A harness that is not on this
// machine is no target.
func instructionTargets(facts harness.Facts, spec InstructionSpec, filter []harness.ID) []harness.ID {
	var out []harness.ID
	for _, id := range harness.IDs() {
		if (len(spec.Harnesses) > 0 && !slices.Contains(spec.Harnesses, id)) ||
			(len(filter) > 0 && !slices.Contains(filter, id)) || !facts.Installed(id) {
			continue
		}
		if _, ok := facts.InstructionPath(id); ok {
			out = append(out, id)
		}
	}
	return out
}
