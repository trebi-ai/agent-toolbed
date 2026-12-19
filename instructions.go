package toolbed

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"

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
	if st.Files, err = b.instructionPlacer(placed, true).Status(instructionIDs(b.Facts(), spec), targets); err != nil {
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
	files, err := b.instructionPlacer(placed, true).Status(ids, nil)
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

// instructionPlacer makes the placer of the one copy. With dry it plans
// only.
func (b *Bed) instructionPlacer(placed *harness.Placed, dry bool) *harness.InstructionPlacer {
	return harness.NewInstructionPlacer(harness.InstructionPlacerOptions{Facts: b.Facts(), Placed: placed,
		Copy: b.home.Instructions(), Backups: b.home.Backups(), UserHome: b.env.Home, DryRun: dry})
}

// noCopyNote is the note for a missing one copy.
func (b *Bed) noCopyNote(spec InstructionSpec) string {
	if spec.From.Kind() == SkillGitHub {
		return "no copy; sync fetches the source"
	}
	return fmt.Sprintf("no copy; run `%s instructions import <harness>`", b.name)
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
