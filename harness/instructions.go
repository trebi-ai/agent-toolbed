package harness

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"time"

	"github.com/trebi-ai/agent-toolbed/internal/fileedit"
)

// InstructionState is the state of the global instruction file of one
// harness.
type InstructionState string

// The states of a global instruction file. Linked is a link to the one copy,
// or a copy with the recorded hash. Same is a plain file with the text of
// the copy. Differs is a file with other text. Unsupported is a harness with
// no global instruction file.
const (
	InstructionLinked      InstructionState = "linked"
	InstructionMissing     InstructionState = "missing"
	InstructionSame        InstructionState = "same"
	InstructionDiffers     InstructionState = "differs"
	InstructionUnsupported InstructionState = "unsupported"
)

// InstructionStates gives each state, in a fixed order.
func InstructionStates() []InstructionState {
	return []InstructionState{InstructionLinked, InstructionMissing, InstructionSame, InstructionDiffers, InstructionUnsupported}
}

// InstructionAction is what sync does for one global instruction file. Link
// makes a link at a missing file. Replace backs up a file with the same text,
// then makes the link. Keep leaves a link. Leave is for a file with other
// text. Release turns a link back into a plain file.
type InstructionAction string

// The actions for a global instruction file.
const (
	InstructionLink    InstructionAction = "link"
	InstructionReplace InstructionAction = "replace"
	InstructionKeep    InstructionAction = "keep"
	InstructionLeave   InstructionAction = "leave"
	InstructionRelease InstructionAction = "release"
)

// InstructionActions gives each action, in a fixed order.
func InstructionActions() []InstructionAction {
	return []InstructionAction{InstructionLink, InstructionReplace, InstructionKeep, InstructionLeave, InstructionRelease}
}

// InstructionFile is the state of the global instruction file of one
// harness. Installed is true when the harness is on this machine. Target is
// true when sync links the file. Copy marks a copy in place of a link.
type InstructionFile struct {
	Harness   ID               `json:"harness"`
	Path      string           `json:"path"`
	State     InstructionState `json:"state"`
	Installed bool             `json:"installed"`
	Target    bool             `json:"target"`
	Copy      bool             `json:"copy,omitempty"`
	Note      string           `json:"note,omitempty"`
}

// InstructionChange is what sync did for one global instruction file. From
// is the state before. Backup is the copy of the old file.
type InstructionChange struct {
	Harness ID                `json:"harness"`
	Path    string            `json:"path"`
	From    InstructionState  `json:"from"`
	Action  InstructionAction `json:"action"`
	Backup  string            `json:"backup,omitempty"`
	Err     error             `json:"-"`
}

// MarshalJSON writes Err as text.
func (c InstructionChange) MarshalJSON() ([]byte, error) {
	v := struct {
		Harness ID                `json:"harness"`
		Path    string            `json:"path"`
		From    InstructionState  `json:"from"`
		Action  InstructionAction `json:"action"`
		Backup  string            `json:"backup,omitempty"`
		Error   string            `json:"error,omitempty"`
	}{Harness: c.Harness, Path: c.Path, From: c.From, Action: c.Action, Backup: c.Backup}
	if c.Err != nil {
		v.Error = c.Err.Error()
	}
	return json.Marshal(v)
}

// InstructionPlacerOptions configures an InstructionPlacer. Copy is the path
// of the one copy.
type InstructionPlacerOptions struct {
	Facts    Facts
	Placed   *Placed
	Copy     string
	Backups  string
	UserHome string
	DryRun   bool
	Now      func() time.Time
}

// InstructionPlacer links the global instruction file of each harness to the
// one copy, and turns a link back into a plain file.
type InstructionPlacer struct {
	facts  Facts
	placed *Placed
	copy   string
	ed     *fileedit.Editor
	dryRun bool
}

// instructionCopy is the one copy: its bytes, and whether they were read.
type instructionCopy struct {
	data []byte
	ok   bool
}

// NewInstructionPlacer makes an InstructionPlacer. A nil Placed is an empty
// record.
func NewInstructionPlacer(o InstructionPlacerOptions) *InstructionPlacer {
	placed := o.Placed
	if placed == nil {
		placed = &Placed{Version: 1, Skills: []PlacedSkill{}, MCP: []PlacedMCP{}}
	}
	ed := fileedit.NewEditor(o.Backups, o.UserHome, o.Now)
	if o.DryRun {
		ed = ed.DryRun()
	}
	copyPath := ""
	if o.Copy != "" {
		copyPath = absPath(o.Copy)
	}
	return &InstructionPlacer{facts: o.Facts, placed: placed, copy: copyPath, ed: ed, dryRun: o.DryRun}
}

// Status gives one row for each id, in IDs order. Target is true for a
// target. A row reads the file through a link. A link to the copy, or a
// copy with the recorded hash, is linked, also with no record. No file is
// missing. Equal bytes with the copy are same, other bytes are differs. A
// harness with no global instruction file is unsupported.
func (p *InstructionPlacer) Status(ids []ID, targets []ID) ([]InstructionFile, error) {
	copyText, err := p.readCopy()
	if err != nil {
		return nil, err
	}
	var out []InstructionFile
	for _, id := range inIDsOrder(ids) {
		row, err := p.status(id, slices.Contains(targets, id), copyText)
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, nil
}

// Apply acts on each row with Target and Installed true. A missing file
// gives a link. A file with the same text gives a replace with a backup. A
// link gives a keep. A file with other text gives a leave. It records each
// link. When the file system refuses a link, it writes a copy and records
// the copy with its hash. A per-file error goes into its change.
func (p *InstructionPlacer) Apply(ctx context.Context, files []InstructionFile) ([]InstructionChange, error) {
	_ = ctx
	var out []InstructionChange
	var errs []error
	for _, f := range files {
		if !f.Target || !f.Installed || f.State == InstructionUnsupported {
			continue
		}
		ch, err := p.apply(f)
		if err != nil {
			ch.Err = err
			errs = append(errs, err)
		}
		out = append(out, ch)
	}
	return out, errors.Join(errs...)
}

// Release turns each recorded link of a harness that is not in keep back
// into a plain file with the text of the one copy, and drops its record. A
// file with other text stays as it is. When the one copy is gone, it
// removes a link to it and leaves a copy. A per-file error goes into its
// change.
func (p *InstructionPlacer) Release(ctx context.Context, keep []ID) ([]InstructionChange, error) {
	_ = ctx
	copyText, err := p.readCopy()
	if err != nil {
		return nil, err
	}
	var out []InstructionChange
	var errs []error
	for _, rec := range slices.Clone(p.placed.Instructions) {
		if slices.Contains(keep, rec.Harness) {
			continue
		}
		ch, rerr := p.release(rec, copyText)
		if rerr != nil {
			ch.Err = rerr
			errs = append(errs, rerr)
		}
		if ch.Action != "" {
			out = append(out, ch)
		}
		if rerr == nil && !p.dryRun {
			p.placed.DropInstruction(rec.Link)
		}
	}
	return out, errors.Join(errs...)
}

// status gives the row of one harness.
func (p *InstructionPlacer) status(id ID, target bool, copyText instructionCopy) (InstructionFile, error) {
	row := InstructionFile{Harness: id, Installed: p.facts.Installed(id), Target: target}
	path, ok := p.facts.InstructionPath(id)
	if !ok {
		row.State, row.Note = InstructionUnsupported, "no global instruction file"
		return row, nil
	}
	row.Path = path
	rec, recorded := p.placed.Instruction(path)
	row.Copy = recorded && rec.Copy
	data, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		row.State = InstructionMissing
	case err != nil:
		return row, fmt.Errorf("read %s: %w", path, err)
	case p.owned(path, rec, data):
		row.State = InstructionLinked
	case copyText.ok && bytes.Equal(data, copyText.data):
		row.State = InstructionSame
	default:
		row.State, row.Note = InstructionDiffers, "the file has other text; it stays"
	}
	return row, nil
}

// owned is true when the file is a link to the copy, or a copy with the
// recorded hash.
func (p *InstructionPlacer) owned(path string, rec PlacedInstruction, data []byte) bool {
	if rec.Copy {
		return bytesHash(data) == rec.SHA256
	}
	t, ok := linkTarget(path)
	return ok && samePath(t, p.copy)
}

// apply acts on one row.
func (p *InstructionPlacer) apply(f InstructionFile) (InstructionChange, error) {
	ch := InstructionChange{Harness: f.Harness, Path: f.Path, From: f.State}
	switch f.State {
	case InstructionLinked:
		return p.keep(f, ch)
	case InstructionSame:
		return p.link(f, ch, InstructionReplace)
	case InstructionMissing:
		return p.link(f, ch, InstructionLink)
	default:
		p.drop(f.Path)
		ch.Action = InstructionLeave
		return ch, nil
	}
}

// keep leaves a link. It writes a copy again when the one copy changed and
// the file still has the recorded hash.
func (p *InstructionPlacer) keep(f InstructionFile, ch InstructionChange) (InstructionChange, error) {
	ch.Action = InstructionKeep
	rec, _ := p.placed.Instruction(f.Path)
	if !rec.Copy {
		p.record(PlacedInstruction{Harness: f.Harness, Link: f.Path, Target: p.copy})
		return ch, nil
	}
	data, err := os.ReadFile(p.copy)
	if err != nil {
		return ch, fmt.Errorf("read %s: %w", p.copy, err)
	}
	if bytesHash(data) == rec.SHA256 {
		return ch, nil
	}
	ch.Backup, err = p.put(f, data)
	return ch, err
}

// link makes the link of one row, or writes a copy when the file system has
// no links.
func (p *InstructionPlacer) link(f InstructionFile, ch InstructionChange, action InstructionAction) (InstructionChange, error) {
	ed, err := p.ed.Link(f.Path, p.copy)
	if errors.Is(err, fileedit.ErrNoLink) {
		return p.copyFile(f, ch, action)
	}
	if err != nil {
		return ch, err
	}
	ch.Action, ch.Backup = action, ed.Backup
	p.record(PlacedInstruction{Harness: f.Harness, Link: f.Path, Target: p.copy})
	return ch, nil
}

// copyFile writes a copy of the one copy in place of a link.
func (p *InstructionPlacer) copyFile(f InstructionFile, ch InstructionChange, action InstructionAction) (InstructionChange, error) {
	data, err := os.ReadFile(p.copy)
	if err != nil {
		return ch, fmt.Errorf("read %s: %w", p.copy, err)
	}
	ch.Action = action
	ch.Backup, err = p.put(f, data)
	return ch, err
}

// put writes data to the file as a plain file and records the copy.
func (p *InstructionPlacer) put(f InstructionFile, data []byte) (string, error) {
	ed, err := p.ed.Put(f.Path, data)
	if err != nil {
		return "", err
	}
	p.record(PlacedInstruction{Harness: f.Harness, Link: f.Path, Target: p.copy, Copy: true, SHA256: bytesHash(data)})
	return ed.Backup, nil
}

// release turns one recorded link back into a plain file. It gives no
// change when the file is gone.
func (p *InstructionPlacer) release(rec PlacedInstruction, copyText instructionCopy) (InstructionChange, error) {
	ch := InstructionChange{Harness: rec.Harness, Path: rec.Link, From: InstructionLinked}
	if _, err := os.Lstat(rec.Link); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return InstructionChange{}, nil
		}
		return ch, fmt.Errorf("read %s: %w", rec.Link, err)
	}
	ours, err := p.ours(rec)
	if err != nil || !ours {
		ch.From, ch.Action = InstructionDiffers, InstructionLeave
		return ch, err
	}
	ch.Action = InstructionRelease
	if copyText.ok {
		ed, perr := p.ed.Put(rec.Link, copyText.data)
		ch.Backup, err = ed.Backup, perr
		return ch, err
	}
	if !rec.Copy && !p.dryRun {
		err = os.Remove(rec.Link) // a link to a copy that is gone
	}
	return ch, err
}

// ours is true when the file of a record is still the link of toolbed, or
// the copy with the recorded hash.
func (p *InstructionPlacer) ours(rec PlacedInstruction) (bool, error) {
	data, err := os.ReadFile(rec.Link)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, fmt.Errorf("read %s: %w", rec.Link, err)
	}
	if rec.Copy {
		return err == nil && bytesHash(data) == rec.SHA256, nil
	}
	t, ok := linkTarget(rec.Link)
	return ok && (samePath(t, p.copy) || samePath(t, rec.Target)), nil
}

// readCopy gives the bytes of the one copy. A missing copy is no error.
func (p *InstructionPlacer) readCopy() (instructionCopy, error) {
	data, err := os.ReadFile(p.copy)
	if errors.Is(err, fs.ErrNotExist) {
		return instructionCopy{}, nil
	}
	if err != nil {
		return instructionCopy{}, fmt.Errorf("read %s: %w", p.copy, err)
	}
	return instructionCopy{data: data, ok: true}, nil
}

// record keeps a link in the record. A dry run changes no record.
func (p *InstructionPlacer) record(i PlacedInstruction) {
	if !p.dryRun {
		p.placed.SetInstruction(i)
	}
}

// drop removes a link from the record. A dry run changes no record.
func (p *InstructionPlacer) drop(link string) {
	if !p.dryRun {
		p.placed.DropInstruction(link)
	}
}

// inIDsOrder gives ids in the order of IDs, each one time.
func inIDsOrder(ids []ID) []ID {
	var out []ID
	for _, id := range IDs() {
		if slices.Contains(ids, id) {
			out = append(out, id)
		}
	}
	return out
}

// bytesHash gives the sha256 of data with its prefix.
func bytesHash(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}
