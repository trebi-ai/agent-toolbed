package toolbed

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/trebi-ai/agent-toolbed/harness"
)

// SkillKind names the kind of a skill source.
type SkillKind string

// The kinds of skill source.
const (
	SkillCommand SkillKind = "command"
	SkillGitHub  SkillKind = "github"
	SkillOwn     SkillKind = "own"
	SkillLocal   SkillKind = "local"
	SkillSet     SkillKind = "set"
)

// SkillKinds gives each skill source kind, in a fixed order.
func SkillKinds() []SkillKind {
	return []SkillKind{SkillCommand, SkillGitHub, SkillOwn, SkillLocal, SkillSet}
}

// SkillSource names where a skill or a set of skills comes from.
type SkillSource string

// ErrSkillSource means that a source gave no skill.
var ErrSkillSource = errors.New("toolbed: the source gave no skill")

// ParseSkillSource reads own, github:<owner>/<repo>[/<path>][@<ref>],
// local:<path>, or set:<name>.
func ParseSkillSource(s string) (SkillSource, error) {
	if s == string(SkillOwn) {
		return SkillSource(s), nil
	}
	scheme, rest, ok := strings.Cut(s, ":")
	if !ok {
		return "", fmt.Errorf("%w: skill source %q: use own, github:<owner>/<repo>[/<path>][@<ref>] or local:<path>", ErrInvalid, s)
	}
	var err error
	switch scheme {
	case "github":
		err = parseGitHubSkillSource(s, rest)
	case "local":
		err = parseLocalSkillSource(s, rest)
	case "set":
		if !setName.MatchString(rest) {
			err = fmt.Errorf("%w: set name %q: use lowercase letters, digits and -", ErrInvalid, rest)
		}
	default:
		return "", fmt.Errorf("%w: skill source %q: unknown scheme %q", ErrInvalid, s, scheme)
	}
	if err != nil {
		return "", err
	}
	return SkillSource(s), nil
}

// Kind gives the kind of the source.
func (s SkillSource) Kind() SkillKind {
	switch {
	case s == SkillSource(SkillOwn):
		return SkillOwn
	case strings.HasPrefix(string(s), "github:"):
		return SkillGitHub
	case strings.HasPrefix(string(s), "local:"):
		return SkillLocal
	case strings.HasPrefix(string(s), "set:"):
		return SkillSet
	}
	return ""
}

// GitHub gives the parts of a github source.
func (s SkillSource) GitHub() (owner, repo, path, ref string, ok bool) {
	if s.Kind() != SkillGitHub {
		return "", "", "", "", false
	}
	rest := strings.TrimPrefix(string(s), "github:")
	if i := strings.LastIndex(rest, "@"); i >= 0 {
		ref, rest = rest[i+1:], rest[:i]
	}
	parts := strings.Split(rest, "/")
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return "", "", "", "", false
	}
	return parts[0], parts[1], strings.Join(parts[2:], "/"), ref, true
}

// Local gives the folder of a local source. It expands ~/ with userHome
// and ./ with base.
func (s SkillSource) Local(userHome, base string) (string, bool) {
	if s.Kind() != SkillLocal {
		return "", false
	}
	p := strings.TrimPrefix(string(s), "local:")
	switch {
	case strings.HasPrefix(p, "~/"):
		return filepath.Join(userHome, filepath.FromSlash(p[2:])), true
	case strings.HasPrefix(p, "./"):
		if base == "" {
			base = "."
		}
		return filepath.Join(base, filepath.FromSlash(p[2:])), true
	case strings.HasPrefix(p, "/"):
		return filepath.FromSlash(p), true
	}
	return "", false
}

// SkillSpec is the skills part of a tool entry.
type SkillSpec struct {
	Command   []string              `json:"command,omitempty"`
	From      SkillSource           `json:"from,omitempty"`
	For       map[harness.ID]string `json:"for,omitempty"`
	Harnesses []harness.ID          `json:"harnesses,omitempty"`
}

// Kind gives the source kind of the spec: command when Command is set,
// else the kind of From.
func (s SkillSpec) Kind() SkillKind {
	if len(s.Command) > 0 {
		return SkillCommand
	}
	return s.From.Kind()
}

// UnmarshalYAML takes the scalar own or a mapping with command, from, for,
// and harnesses.
func (s *SkillSpec) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		if n.Value != string(SkillOwn) {
			return skillErr(n.Line, "skills: use own or a mapping")
		}
		*s = SkillSpec{From: SkillSource(SkillOwn)}
		return nil
	}
	if n.Kind != yaml.MappingNode {
		return skillErr(n.Line, "skills: use own or a mapping")
	}
	var out SkillSpec
	hasCommand, hasFrom := false, false
	for i := 0; i < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		switch k.Value {
		case "command":
			hasCommand = true
		case "from":
			hasFrom = true
		}
		if err := decodeSkillField(k, v, &out); err != nil {
			return err
		}
	}
	if hasCommand == hasFrom {
		return skillErr(n.Line, "skills: set one of command or from")
	}
	if hasCommand && len(out.Command) == 0 {
		return skillErr(n.Line, "skills: command is empty")
	}
	if err := out.validateAt(n.Line); err != nil {
		return err
	}
	*s = out
	return nil
}

// validate gives an error for a spec that does not validate.
func (s SkillSpec) validate() error { return s.validateAt(0) }

func (s SkillSpec) validateAt(line int) error {
	cmdSet, fromSet := len(s.Command) > 0, s.From != ""
	if cmdSet == fromSet {
		return skillErr(line, "skills: set one of command or from")
	}
	if cmdSet {
		if n := strings.Count(strings.Join(s.Command, " "), "{dir}"); n != 1 {
			return skillErr(line, "skills: command must hold {dir} once")
		}
	} else if _, err := ParseSkillSource(string(s.From)); err != nil {
		return skillErr(line, "skills: from: %s", detail(err))
	}
	for _, id := range slices.Sorted(maps.Keys(s.For)) {
		if _, err := harness.ParseID(string(id)); err != nil {
			return skillErr(line, "skills: for: %v", err)
		}
		if err := checkVariant(s.For[id]); err != nil {
			return skillErr(line, "skills: for %s: %s", id, detail(err))
		}
	}
	for _, id := range s.Harnesses {
		if _, err := harness.ParseID(string(id)); err != nil {
			return skillErr(line, "skills: harnesses: %v", err)
		}
	}
	return nil
}

// node gives the YAML node of the spec.
func (s SkillSpec) node() *yaml.Node {
	if len(s.Command) == 0 && s.From == SkillSource(SkillOwn) && len(s.For) == 0 && len(s.Harnesses) == 0 {
		return scalar(string(SkillOwn))
	}
	m := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Style: yaml.FlowStyle}
	if len(s.Command) > 0 {
		seq := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Style: yaml.FlowStyle}
		for _, v := range s.Command {
			seq.Content = append(seq.Content, scalar(v))
		}
		m.Content = append(m.Content, scalar("command"), seq)
	}
	if s.From != "" {
		m.Content = append(m.Content, scalar("from"), scalar(string(s.From)))
	}
	if len(s.For) > 0 {
		fm := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Style: yaml.FlowStyle}
		for _, id := range slices.Sorted(maps.Keys(s.For)) {
			fm.Content = append(fm.Content, scalar(string(id)), scalar(s.For[id]))
		}
		m.Content = append(m.Content, scalar("for"), fm)
	}
	if len(s.Harnesses) > 0 {
		seq := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Style: yaml.FlowStyle}
		for _, id := range s.Harnesses {
			seq.Content = append(seq.Content, scalar(string(id)))
		}
		m.Content = append(m.Content, scalar("harnesses"), seq)
	}
	return m
}

// LockSkill is the locked hash of one skill. Commit is set for a git
// source.
type LockSkill struct {
	SHA256 string `yaml:"sha256" json:"sha256"`
	Commit string `yaml:"commit,omitempty" json:"commit,omitempty"`
}

// MarshalYAML writes the scalar when Commit is empty, else a mapping.
func (l LockSkill) MarshalYAML() (any, error) {
	if l.Commit == "" {
		return scalar(l.SHA256), nil
	}
	return &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Style: yaml.FlowStyle, Content: []*yaml.Node{
		scalar("sha256"), scalar(l.SHA256),
		scalar("commit"), scalar(l.Commit),
	}}, nil
}

// UnmarshalYAML takes the scalar hash or a mapping with sha256 and commit.
func (l *LockSkill) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		*l = LockSkill{SHA256: n.Value}
		return nil
	}
	var v struct {
		SHA256 string `yaml:"sha256"`
		Commit string `yaml:"commit"`
	}
	if err := decodeKnown(n, &v); err != nil {
		return err
	}
	*l = LockSkill(v)
	return nil
}

// SkillHash gives the content hash of one skill folder. It covers the
// sorted slash paths, the kind, the exec bit, the link targets, and the
// file content. It skips .git and .DS_Store.
func SkillHash(fsys fs.FS) (string, error) {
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
	write := func(v string) {
		fmt.Fprintf(h, "%d:%s", len(v), v)
	}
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

func parseGitHubSkillSource(s, rest string) error {
	base := rest
	if i := strings.LastIndex(base, "@"); i >= 0 {
		if base[i+1:] == "" {
			return fmt.Errorf("%w: skill source %q: empty ref", ErrInvalid, s)
		}
		base = base[:i]
	}
	parts := strings.Split(base, "/")
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return fmt.Errorf("%w: skill source %q: a github source needs an owner and a repo", ErrInvalid, s)
	}
	if slices.Contains(parts, "..") {
		return fmt.Errorf("%w: skill source %q: a path must not hold a parent segment", ErrInvalid, s)
	}
	return nil
}

func parseLocalSkillSource(s, rest string) error {
	if !strings.HasPrefix(rest, "~/") && !strings.HasPrefix(rest, "/") && !strings.HasPrefix(rest, "./") {
		return fmt.Errorf("%w: skill source %q: a local path starts with ~/, /, or ./", ErrInvalid, s)
	}
	if slices.Contains(strings.FieldsFunc(rest, func(r rune) bool { return r == '/' || r == '\\' }), "..") {
		return fmt.Errorf("%w: skill source %q: a path must not hold a parent segment", ErrInvalid, s)
	}
	return nil
}

func decodeSkillField(k, v *yaml.Node, out *SkillSpec) error {
	switch k.Value {
	case "command":
		if err := v.Decode(&out.Command); err != nil {
			return skillErr(k.Line, "skills: command: %v", err)
		}
	case "from":
		if v.Kind != yaml.ScalarNode {
			return skillErr(k.Line, "skills: from must be a source")
		}
		src, err := ParseSkillSource(v.Value)
		if err != nil {
			return skillErr(k.Line, "skills: from: %s", detail(err))
		}
		out.From = src
	case "for":
		return decodeSkillFor(k, v, out)
	case "harnesses":
		return decodeSkillHarnesses(k, v, out)
	default:
		return skillErr(k.Line, "skills: unknown key %q", k.Value)
	}
	return nil
}

func decodeSkillFor(k, v *yaml.Node, out *SkillSpec) error {
	var m map[string]string
	if err := v.Decode(&m); err != nil {
		return skillErr(k.Line, "skills: for: %v", err)
	}
	out.For = make(map[harness.ID]string, len(m))
	for _, key := range slices.Sorted(maps.Keys(m)) {
		id, err := harness.ParseID(key)
		if err != nil {
			return skillErr(k.Line, "skills: for: %v", err)
		}
		if err := checkVariant(m[key]); err != nil {
			return skillErr(k.Line, "skills: for %s: %s", key, detail(err))
		}
		out.For[id] = m[key]
	}
	return nil
}

func decodeSkillHarnesses(k, v *yaml.Node, out *SkillSpec) error {
	ids, err := decodeHarnessIDs(v)
	if err != nil {
		return skillErr(k.Line, "skills: harnesses: %v", err)
	}
	out.Harnesses = ids
	return nil
}

// decodeHarnessIDs reads a list of harness names.
func decodeHarnessIDs(v *yaml.Node) ([]harness.ID, error) {
	var names []string
	if err := v.Decode(&names); err != nil {
		return nil, err
	}
	var out []harness.ID
	for _, name := range names {
		id, err := harness.ParseID(name)
		if err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, nil
}

func checkVariant(v string) error {
	name, variant, ok := strings.Cut(v, "@")
	if !ok || name == "" || variant == "" || strings.Contains(variant, "@") {
		return fmt.Errorf("%w: %q: use <name>@<variant>", ErrInvalid, v)
	}
	return nil
}

func skillErr(line int, format string, a ...any) error {
	where := ""
	if line > 0 {
		where = fmt.Sprintf("line %d: ", line)
	}
	return fmt.Errorf("%w: %s%s", ErrInvalid, where, fmt.Sprintf(format, a...))
}
