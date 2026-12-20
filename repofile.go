package toolbed

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// RepoFile is .toolbed.yaml at the root of a repository: the tools that
// the repository needs. A needs file has the same format.
type RepoFile struct {
	Needs []string
	Tools map[string]ToolSpec
	file  *yamlFile
}

const RepoFileName = ".toolbed.yaml"

// emptyRepoFile is the text of a repository file that does not exist yet.
const emptyRepoFile = "needs: []\n"

var ErrNoRepository = errors.New("toolbed: not in a repository")

// LoadRepoFile reads a repository file or a needs file. A missing file gives
// an empty file.
func LoadRepoFile(path string) (*RepoFile, error) {
	f, err := readYAMLFile(path, emptyRepoFile)
	if err != nil {
		return nil, err
	}
	r := &RepoFile{file: f}
	if err := r.decode(); err != nil {
		return nil, err
	}
	return r, nil
}

// FindRepoFile walks up from dir to the root of the repository: the first
// folder with a .git folder or a .git file, so a worktree counts as its
// repository. It gives the path of the repository file there, and ok false
// when that file does not exist. The walk stops below userHome, so a home
// folder in git is not a repository. The path is empty when dir is not in a
// repository.
func FindRepoFile(dir, userHome string) (path string, ok bool, err error) {
	dir, err = filepath.Abs(dir)
	if err != nil {
		return "", false, fmt.Errorf("find %s: %w", RepoFileName, err)
	}
	userHome = filepath.Clean(userHome)
	for {
		if userHome != "." && dir == userHome {
			return "", false, nil
		}
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			p := filepath.Join(dir, RepoFileName)
			_, err := os.Stat(p)
			switch {
			case err == nil:
				return p, true, nil
			case errors.Is(err, fs.ErrNotExist):
				return p, false, nil
			default:
				return "", false, fmt.Errorf("find %s: %w", RepoFileName, err)
			}
		}
		up := filepath.Dir(dir)
		if up == dir {
			return "", false, nil
		}
		dir = up
	}
}

func (r *RepoFile) Path() string { return r.file.path }

// Bytes gives the text of the file with the edits.
func (r *RepoFile) Bytes() ([]byte, error) { return r.file.src, nil }

// Add adds name at the end of needs. It gives false when it is there.
func (r *RepoFile) Add(name string) (bool, error) {
	if err := checkName(name); err != nil {
		return false, err
	}
	if slices.Contains(r.Needs, name) {
		return false, nil
	}
	return true, r.editNeeds(func(seq *yaml.Node) { seq.Content = append(seq.Content, scalar(name)) })
}

// Remove removes name from needs. It gives false when it is not there.
func (r *RepoFile) Remove(name string) (bool, error) {
	if !slices.Contains(r.Needs, name) {
		return false, nil
	}
	return true, r.editNeeds(func(seq *yaml.Node) {
		seq.Content = slices.DeleteFunc(seq.Content, func(n *yaml.Node) bool { return n.Value == name })
	})
}

// SetSkill sets or replaces the skills part of a tool. It gives false when
// nothing changes.
func (r *RepoFile) SetSkill(tool string, s SkillSpec) (bool, error) {
	if err := checkName(tool); err != nil {
		return false, err
	}
	if err := s.validate(); err != nil {
		return false, fmt.Errorf("%w: %s: %s", ErrInvalid, r.file.path, detail(err))
	}
	if err := validateRepoSkill(s); err != nil {
		return false, fmt.Errorf("%w: %s: %s", ErrInvalid, r.file.path, detail(err))
	}
	node := s.node()
	top := r.file.top()
	ti := keyIndex(top, "tools")
	if ti < 0 {
		v := &yaml.Node{}
		mergeSpec(v, ToolSpec{Skills: &s})
		tools := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{scalar(tool), v}}
		return true, r.edit(func() error { return r.file.appendTop(scalar("tools"), tools) })
	}
	tools := top.Content[ti+1]
	if tools.Kind != yaml.MappingNode {
		*tools = yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	}
	i := keyIndex(tools, tool)
	if i >= 0 {
		entry := tools.Content[i+1]
		if entry.Kind == yaml.ScalarNode && entry.Tag == "!!null" {
			entry = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			tools.Content[i+1] = entry
		}
		if !setKey(entry, "skills", node) {
			return false, nil
		}
		return true, r.edit(func() error { return r.file.setEntry(tools, i) })
	}
	v := &yaml.Node{}
	mergeSpec(v, ToolSpec{Skills: &s})
	if len(tools.Content) == 0 || tools.Style == yaml.FlowStyle {
		tools.Content = append(tools.Content, scalar(tool), v)
		return true, r.edit(func() error { return r.file.setEntry(top, ti) })
	}
	return true, r.edit(func() error { return r.file.appendEntry(tools, scalar(tool), v) })
}

// SetSource sets or replaces the from of a tool and adds the tool to needs
// when it is not there. The other keys of the entry and the comments of
// the file stay. from must be a source that ParseSource takes. It gives
// false when the file has the need and the source already. Save writes the
// file.
func (r *RepoFile) SetSource(tool string, from Source) (bool, error) {
	if err := checkName(tool); err != nil {
		return false, err
	}
	if from == "" {
		return false, fmt.Errorf("%w: %s: from is empty", ErrInvalid, r.file.path)
	}
	if _, err := ParseSource(string(from)); err != nil {
		return false, fmt.Errorf("%w: %s: %s", ErrInvalid, r.file.path, detail(err))
	}
	if slices.Contains(r.Needs, tool) && r.Tools[tool].From == from {
		return false, nil
	}
	set, err := r.setFrom(tool, from)
	if err != nil {
		return false, err
	}
	added, err := r.Add(tool)
	return set || added, err
}

// RemoveSkill removes the skills part of a tool. An entry that is empty
// after it stays as a declared name. It gives false when the part is not
// there.
func (r *RepoFile) RemoveSkill(tool string) (bool, error) {
	changed, err := r.file.removeSkill(tool)
	if err != nil || !changed {
		return false, err
	}
	return true, r.edit(func() error { return nil })
}

// Save writes the file when its bytes change.
func (r *RepoFile) Save() error { return r.file.save() }

// setFrom sets the from of the entry of a tool and adds the entry when it
// is not there. It gives false when the entry has that from already.
func (r *RepoFile) setFrom(tool string, from Source) (bool, error) {
	top := r.file.top()
	ti := keyIndex(top, "tools")
	if ti < 0 {
		v := &yaml.Node{}
		mergeSpec(v, ToolSpec{From: from})
		tools := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{scalar(tool), v}}
		return true, r.edit(func() error { return r.file.appendTop(scalar("tools"), tools) })
	}
	tools := top.Content[ti+1]
	if tools.Kind != yaml.MappingNode {
		*tools = yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	}
	if i := keyIndex(tools, tool); i >= 0 {
		if !mergeSpec(tools.Content[i+1], ToolSpec{From: from}) {
			return false, nil
		}
		return true, r.edit(func() error { return r.file.setEntry(tools, i) })
	}
	v := &yaml.Node{}
	mergeSpec(v, ToolSpec{From: from})
	if len(tools.Content) == 0 || tools.Style == yaml.FlowStyle {
		tools.Content = append(tools.Content, scalar(tool), v)
		return true, r.edit(func() error { return r.file.setEntry(top, ti) })
	}
	return true, r.edit(func() error { return r.file.appendEntry(tools, scalar(tool), v) })
}

// edit runs one change of the text and reads the fields again.
func (r *RepoFile) edit(change func() error) error {
	if err := change(); err != nil {
		return err
	}
	return r.decode()
}

// editNeeds changes the needs sequence and writes its entry again. A flow
// sequence stays a flow sequence.
func (r *RepoFile) editNeeds(change func(seq *yaml.Node)) error {
	top := r.file.top()
	i := keyIndex(top, "needs")
	if i < 0 {
		seq := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Style: yaml.FlowStyle}
		change(seq)
		if err := r.file.appendTop(scalar("needs"), seq); err != nil {
			return err
		}
		return r.decode()
	}
	seq := top.Content[i+1]
	if seq.Kind != yaml.SequenceNode {
		*seq = yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Style: yaml.FlowStyle}
	}
	change(seq)
	if err := r.file.setEntry(top, i); err != nil {
		return err
	}
	return r.decode()
}

func (r *RepoFile) decode() error {
	f := r.file
	r.Needs = nil
	r.Tools = map[string]ToolSpec{}
	top := f.top()
	for i := 0; i < len(top.Content); i += 2 {
		k, v := top.Content[i], top.Content[i+1]
		switch k.Value {
		case "needs":
			if v.Tag == "!!null" {
				continue
			}
			if v.Kind != yaml.SequenceNode {
				return f.errorf(v, "needs must be a list of tool names")
			}
			for _, n := range v.Content {
				if err := checkName(n.Value); err != nil {
					return f.errorf(n, "tool name %q: use letters, digits and . _ @ + -, or @scope/name", n.Value)
				}
				r.Needs = append(r.Needs, n.Value)
			}
		case "tools":
			if err := r.decodeTools(v); err != nil {
				return err
			}
		default:
			return f.errorf(k, "unknown key %q: this file has needs and tools", k.Value)
		}
	}
	return nil
}

// decodeTools reads the optional tools mapping of a repository file. A
// repository tool entry holds a from and a skills part.
func (r *RepoFile) decodeTools(v *yaml.Node) error {
	f := r.file
	if v.Tag == "!!null" {
		return nil
	}
	if v.Kind != yaml.MappingNode {
		return f.errorf(v, "tools must be a mapping")
	}
	for i := 0; i < len(v.Content); i += 2 {
		k, val := v.Content[i], v.Content[i+1]
		if err := checkName(k.Value); err != nil {
			return f.errorf(k, "tool name %q: use letters, digits and . _ @ + -, or @scope/name", k.Value)
		}
		spec, err := r.decodeTool(val)
		if err != nil {
			return err
		}
		r.Tools[k.Value] = spec
	}
	return nil
}

func (r *RepoFile) decodeTool(v *yaml.Node) (ToolSpec, error) {
	f := r.file
	var spec ToolSpec
	if v.Tag == "!!null" {
		return spec, nil
	}
	if v.Kind != yaml.MappingNode {
		return spec, f.errorf(v, "a tool entry must be empty or a mapping")
	}
	for i := 0; i < len(v.Content); i += 2 {
		k, val := v.Content[i], v.Content[i+1]
		switch k.Value {
		case "from":
			s, err := ParseSource(val.Value)
			if err != nil {
				return spec, f.errorf(val, "from: %s", detail(err))
			}
			spec.From = s
		case "skills":
			spec.Skills = &SkillSpec{}
			if err := spec.Skills.UnmarshalYAML(val); err != nil {
				return spec, f.errorf(val, "skills: %s", detail(err))
			}
			if err := validateRepoSkill(*spec.Skills); err != nil {
				return spec, f.errorf(val, "skills: %s", detail(err))
			}
		default:
			return spec, f.errorf(k, "unknown key %q in a repository tool entry: only from and skills are allowed", k.Value)
		}
	}
	return spec, nil
}

// validateRepoSkill keeps a repository local source inside the repository.
func validateRepoSkill(s SkillSpec) error {
	if s.Kind() != SkillLocal {
		return nil
	}
	raw := strings.TrimPrefix(string(s.From), "local:")
	if !strings.HasPrefix(raw, "./") {
		return fmt.Errorf("%w: skills: from: %s: a repository local source starts with ./", ErrInvalid, s.From)
	}
	rel := filepath.Clean(filepath.FromSlash(strings.TrimPrefix(raw, "./")))
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return fmt.Errorf("%w: skills: from: %s: the path leaves the repository", ErrInvalid, s.From)
	}
	for _, part := range strings.FieldsFunc(raw, func(r rune) bool { return r == '/' || r == '\\' }) {
		if part == ".." {
			return fmt.Errorf("%w: skills: from: %s: a path must not hold a parent segment", ErrInvalid, s.From)
		}
	}
	return nil
}
