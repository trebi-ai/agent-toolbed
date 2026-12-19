package toolbed

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/trebi-ai/agent-toolbed/harness"
)

// Match says how close a local version must be to the locked version.
type Match string

// Config is toolbed.yaml, the tools of the person. A product layer uses the
// same format.
type Config struct {
	Version      int
	VersionMatch Match
	AutoInstall  *bool
	Layers       []LayerName
	Include      []Include
	Needs        []string
	Tools        map[string]ToolSpec
	// Instructions is the top-level instructions entry. Only the user file
	// counts: an include and a product layer cannot set it.
	Instructions *InstructionSpec
	file         *yamlFile
}

// Include is a file that adds one more layer after the file that names it.
type Include string

// SetName gives the name of a set include: true for "set:<name>".
func (i Include) SetName() (string, bool) {
	name, ok := strings.CutPrefix(string(i), "set:")
	return name, ok
}

// Resolve gives the absolute path of the include. A set is under setsDir, a
// path that starts with "~/" is under userHome, a relative path is under
// fileDir, and an absolute path stays.
func (i Include) Resolve(fileDir, userHome, setsDir string) (string, error) {
	s := string(i)
	if s == "" {
		return "", fmt.Errorf("%w: include is empty", ErrInvalid)
	}
	if name, ok := i.SetName(); ok {
		if !setName.MatchString(name) {
			return "", fmt.Errorf("%w: set name %q: use lowercase letters, digits and -", ErrInvalid, name)
		}
		return filepath.Join(setsDir, name, "toolbed.yaml"), nil
	}
	if rest, ok := strings.CutPrefix(s, "~/"); ok {
		return filepath.Join(userHome, rest), nil
	}
	if filepath.IsAbs(s) {
		return filepath.Clean(s), nil
	}
	return filepath.Join(fileDir, s), nil
}

// ToolSpec is the entry of one tool. The zero value is a tool with no options.
type ToolSpec struct {
	From         Source     `json:"from,omitempty"`
	State        *StateSpec `json:"state,omitempty"`
	Bins         []string   `json:"bins,omitempty"`
	VersionMatch Match      `json:"version_match,omitempty"`
	Skills       *SkillSpec `json:"skills,omitempty"`
	Login        []string   `json:"login,omitempty"`
	Check        []string   `json:"check,omitempty"`
	MCP          *MCPSpec   `json:"mcp,omitempty"`
}

// MCPAuth names how an MCP server checks its caller.
type MCPAuth string

// The auth kinds of an MCP server.
const (
	MCPAuthNone   MCPAuth = ""
	MCPAuthOAuth  MCPAuth = "oauth"
	MCPAuthBearer MCPAuth = "bearer"
)

// MCPSpec is the MCP server part of a tool entry. Env holds names only.
type MCPSpec struct {
	Command   []string     `yaml:"command,omitempty" json:"command,omitempty"`
	URL       string       `yaml:"url,omitempty" json:"url,omitempty"`
	Auth      MCPAuth      `yaml:"auth,omitempty" json:"auth,omitempty"`
	Env       []string     `yaml:"env,omitempty" json:"env,omitempty"`
	ClientID  string       `yaml:"client_id,omitempty" json:"client_id,omitempty"`
	Scopes    []string     `yaml:"scopes,omitempty" json:"scopes,omitempty"`
	Harnesses []harness.ID `yaml:"harnesses,omitempty" json:"harnesses,omitempty"`
}

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// UnmarshalYAML reads a mapping of an MCP server.
func (s *MCPSpec) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind != yaml.MappingNode {
		return fmt.Errorf("%w: mcp must be a mapping", ErrInvalid)
	}
	var p struct {
		Command   []string     `yaml:"command"`
		URL       string       `yaml:"url"`
		Auth      string       `yaml:"auth"`
		Env       []string     `yaml:"env"`
		ClientID  string       `yaml:"client_id"`
		Scopes    []string     `yaml:"scopes"`
		Harnesses []harness.ID `yaml:"harnesses"`
	}
	if err := decodeKnown(n, &p); err != nil {
		return err
	}
	out := MCPSpec{Command: p.Command, URL: p.URL, Auth: MCPAuth(p.Auth), Env: p.Env,
		ClientID: p.ClientID, Scopes: p.Scopes, Harnesses: p.Harnesses}
	if err := out.validate(); err != nil {
		return err
	}
	*s = out
	return nil
}

func (s MCPSpec) validate() error {
	if err := s.validateParts(); err != nil {
		return err
	}
	if s.URL == "" {
		for _, n := range s.Env {
			if !envName.MatchString(n) {
				return fmt.Errorf("%w: mcp: env %q is not a name", ErrInvalid, n)
			}
		}
	}
	targets := harness.MCPTargets()
	for _, id := range s.Harnesses {
		if _, err := harness.ParseID(string(id)); err != nil {
			return fmt.Errorf("%w: mcp: harnesses: %w", ErrInvalid, err)
		}
		if !slices.Contains(targets, id) {
			return fmt.Errorf("%w: mcp: harnesses: %s is not an MCP target", ErrInvalid, id)
		}
	}
	return nil
}

func (s MCPSpec) validateParts() error {
	hasCommand, hasURL := len(s.Command) > 0, s.URL != ""
	if hasCommand == hasURL {
		return fmt.Errorf("%w: mcp: set one of command or url", ErrInvalid)
	}
	switch s.Auth {
	case MCPAuthNone, MCPAuthOAuth, MCPAuthBearer:
	default:
		return fmt.Errorf("%w: mcp: unknown auth %q", ErrInvalid, s.Auth)
	}
	if hasCommand && s.Auth != MCPAuthNone {
		return fmt.Errorf("%w: mcp: auth needs url", ErrInvalid)
	}
	if hasURL {
		if err := s.validateURL(); err != nil {
			return err
		}
	}
	if s.Auth == MCPAuthBearer && len(s.Env) != 1 {
		return fmt.Errorf("%w: mcp: auth bearer needs one env name", ErrInvalid)
	}
	if s.Auth != MCPAuthOAuth && (s.ClientID != "" || len(s.Scopes) > 0) {
		return fmt.Errorf("%w: mcp: client_id and scopes need auth oauth", ErrInvalid)
	}
	return nil
}

func (s MCPSpec) validateURL() error {
	u, err := url.Parse(s.URL)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return fmt.Errorf("%w: mcp: url %q is not https", ErrInvalid, s.URL)
	}
	if len(s.Env) > 0 && s.Auth != MCPAuthBearer {
		return fmt.Errorf("%w: mcp: env with url needs auth bearer", ErrInvalid)
	}
	if u.Scheme == "http" && !loopbackHost(u.Hostname()) {
		return fmt.Errorf("%w: mcp: url %q is not https", ErrInvalid, s.URL)
	}
	for _, n := range s.Env {
		if !envName.MatchString(n) {
			return fmt.Errorf("%w: mcp: env %q is not a name", ErrInvalid, n)
		}
	}
	return nil
}

func (s MCPSpec) node() *yaml.Node {
	m := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Style: yaml.FlowStyle}
	if len(s.Command) > 0 {
		m.Content = append(m.Content, scalar("command"), stringSeq(s.Command))
	}
	if s.URL != "" {
		m.Content = append(m.Content, scalar("url"), scalar(s.URL))
	}
	if s.Auth != "" {
		m.Content = append(m.Content, scalar("auth"), scalar(string(s.Auth)))
	}
	if len(s.Env) > 0 {
		m.Content = append(m.Content, scalar("env"), stringSeq(s.Env))
	}
	if s.ClientID != "" {
		m.Content = append(m.Content, scalar("client_id"), scalar(s.ClientID))
	}
	if len(s.Scopes) > 0 {
		m.Content = append(m.Content, scalar("scopes"), stringSeq(s.Scopes))
	}
	if len(s.Harnesses) > 0 {
		ids := make([]string, len(s.Harnesses))
		for i, id := range s.Harnesses {
			ids[i] = string(id)
		}
		m.Content = append(m.Content, scalar("harnesses"), stringSeq(ids))
	}
	return m
}

// StateSpec is a folder that holds the state of a tool. The path keeps "~",
// so the file is the same on each machine.
type StateSpec struct {
	Path string   `json:"path"`
	Skip []string `json:"skip,omitempty"`
}

const (
	MatchExact Match = "exact"
	MatchMinor Match = "minor"
	MatchMajor Match = "major"
)

// emptyConfig is the text of a config file that does not exist yet.
const emptyConfig = "version: 1\ntools:\n"

var (
	ErrInvalid  = errors.New("toolbed: invalid")
	ErrNotFound = errors.New("toolbed: not found")

	toolName = regexp.MustCompile(`^(?:@[A-Za-z0-9][A-Za-z0-9._-]*/)?[A-Za-z0-9][A-Za-z0-9._@+-]*$`)
	setName  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
)

// LoadConfig reads a config file. A missing file gives an empty config.
func LoadConfig(path string) (*Config, error) {
	f, err := readYAMLFile(path, emptyConfig)
	if err != nil {
		return nil, err
	}
	c := &Config{file: f}
	if err := c.decode(); err != nil {
		return nil, err
	}
	return c, nil
}

func (m Match) Validate() error {
	switch m {
	case MatchExact, MatchMinor, MatchMajor:
		return nil
	}
	return fmt.Errorf("%w: version_match %q: use exact, minor or major", ErrInvalid, m)
}

// UnmarshalYAML takes a path, or a mapping with path and skip.
func (s *StateSpec) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		*s = StateSpec{Path: n.Value}
	} else {
		var p struct {
			Path string   `yaml:"path"`
			Skip []string `yaml:"skip"`
		}
		if err := decodeKnown(n, &p); err != nil {
			return err
		}
		*s = StateSpec(p)
	}
	if s.Path == "" {
		return fmt.Errorf("line %d: state needs a path", n.Line)
	}
	return nil
}

func (s *StateSpec) node() *yaml.Node {
	if len(s.Skip) == 0 {
		return scalar(s.Path)
	}
	skip := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Style: yaml.FlowStyle}
	for _, v := range s.Skip {
		skip.Content = append(skip.Content, scalar(v))
	}
	return &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Style: yaml.FlowStyle,
		Content: []*yaml.Node{scalar("path"), scalar(s.Path), scalar("skip"), skip}}
}

// Path is the file of the config.
func (c *Config) Path() string { return c.file.path }

// Bytes gives the text of the file with the edits.
func (c *Config) Bytes() ([]byte, error) { return c.file.src, nil }

// Add adds the tool at the end of tools, or sets the given fields of an
// entry that exists. It gives false when nothing changes.
func (c *Config) Add(name string, spec ToolSpec) (bool, error) {
	if err := checkName(name); err != nil {
		return false, err
	}
	top := c.file.top()
	v := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null"}
	ti := keyIndex(top, "tools")
	if ti < 0 {
		mergeSpec(v, spec)
		tools := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{scalar(name), v}}
		return true, c.edit(func() error { return c.file.appendTop(scalar("tools"), tools) })
	}
	tools := top.Content[ti+1]
	if tools.Kind != yaml.MappingNode {
		*tools = yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	}
	i := keyIndex(tools, name)
	if i >= 0 {
		if !mergeSpec(tools.Content[i+1], spec) {
			return false, nil
		}
		return true, c.edit(func() error { return c.file.setEntry(tools, i) })
	}
	mergeSpec(v, spec)
	if len(tools.Content) == 0 || tools.Style == yaml.FlowStyle {
		tools.Content = append(tools.Content, scalar(name), v)
		return true, c.edit(func() error { return c.file.setEntry(top, ti) })
	}
	return true, c.edit(func() error { return c.file.appendEntry(tools, scalar(name), v) })
}

// Remove removes the entry of the tool and the comment lines above it. It
// gives false when the tool is not there.
func (c *Config) Remove(name string) (bool, error) {
	top := c.file.top()
	ti := keyIndex(top, "tools")
	if ti < 0 {
		return false, nil
	}
	tools := top.Content[ti+1]
	i := keyIndex(tools, name)
	if i < 0 {
		return false, nil
	}
	if tools.Style == yaml.FlowStyle {
		tools.Content = slices.Delete(tools.Content, i, i+2)
		return true, c.edit(func() error { return c.file.setEntry(top, ti) })
	}
	return true, c.edit(func() error { return c.file.deleteEntry(tools, i) })
}

// SetSkill sets or replaces the skills part of a tool. It adds the entry
// when it is not there. It gives false when nothing changes.
func (c *Config) SetSkill(tool string, s SkillSpec) (bool, error) {
	if err := checkName(tool); err != nil {
		return false, err
	}
	if err := s.validate(); err != nil {
		return false, fmt.Errorf("%w: %s", ErrInvalid, detail(err))
	}
	return c.setToolPart(tool, "skills", s.node(), func() *yaml.Node {
		v := &yaml.Node{}
		mergeSpec(v, ToolSpec{Skills: &s})
		return v
	})
}

// RemoveSkill removes the skills part of a tool. An entry that is empty
// after it stays as a declared name. It gives false when the part is not
// there.
func (c *Config) RemoveSkill(tool string) (bool, error) {
	changed, err := c.file.removeSkill(tool)
	if err != nil || !changed {
		return false, err
	}
	return true, c.edit(func() error { return nil })
}

// SetMCP sets or replaces the mcp part of a tool. It adds the entry when
// it is not there. It gives false when nothing changes.
func (c *Config) SetMCP(tool string, s MCPSpec) (bool, error) {
	if err := checkName(tool); err != nil {
		return false, err
	}
	if err := s.validate(); err != nil {
		return false, fmt.Errorf("%w: %s", ErrInvalid, detail(err))
	}
	return c.setToolPart(tool, "mcp", s.node(), func() *yaml.Node {
		v := &yaml.Node{}
		mergeSpec(v, ToolSpec{MCP: &s})
		return v
	})
}

// RemoveMCP removes the mcp part of a tool. An entry that is empty after
// it stays as a declared name. It gives false when the part is not there.
func (c *Config) RemoveMCP(tool string) (bool, error) {
	changed, err := c.file.removePart(tool, "mcp")
	if err != nil || !changed {
		return false, err
	}
	return true, c.edit(func() error { return nil })
}

// SetInstructions sets or replaces the instructions entry and keeps the
// comments and the order of the user. A new entry goes after version. A zero
// spec removes the entry. It gives false when nothing changes.
func (c *Config) SetInstructions(s InstructionSpec) (bool, error) {
	zero := s.From == "" && len(s.Harnesses) == 0
	if !zero {
		if err := s.validate(); err != nil {
			return false, fmt.Errorf("%w: %s", ErrInvalid, detail(err))
		}
	}
	top := c.file.top()
	ti := keyIndex(top, "instructions")
	if zero {
		if ti < 0 {
			return false, nil
		}
		return true, c.edit(func() error { return c.file.deleteEntry(top, ti) })
	}
	node := s.node()
	if ti >= 0 {
		if sameNode(top.Content[ti+1], node) {
			return false, nil
		}
		return true, c.edit(func() error {
			node.LineComment = top.Content[ti+1].LineComment
			top.Content[ti+1] = node
			return c.file.setEntry(top, ti)
		})
	}
	return true, c.edit(func() error { return c.file.insertTop("instructions", node) })
}

// HasCommands is true when the entry gives commands of its own.
func (s ToolSpec) HasCommands(tool string) bool {
	if s.From != "" || len(s.Bins) > 0 || s.State != nil {
		return true
	}
	if s.Skills != nil && len(s.Skills.Command) > 0 && s.Skills.Command[0] == tool {
		return true
	}
	if s.MCP != nil && len(s.MCP.Command) > 0 && s.MCP.Command[0] == tool {
		return true
	}
	return s.Skills == nil && s.MCP == nil
}

// AddInclude adds the include at the end of include. It gives false when the
// include is already there.
func (c *Config) AddInclude(i Include) (bool, error) {
	if slices.Contains(c.Include, i) {
		return false, nil
	}
	top := c.file.top()
	inc := append(slices.Clone(c.Include), i)
	seq := includeNode(inc)
	ti := keyIndex(top, "include")
	if ti >= 0 {
		return true, c.edit(func() error {
			seq.LineComment = top.Content[ti+1].LineComment
			top.Content[ti+1] = seq
			return c.file.setEntry(top, ti)
		})
	}
	return true, c.edit(func() error { return c.file.insertTop("include", seq) })
}

// RemoveInclude removes the include from include. It gives false when the
// include is not there.
func (c *Config) RemoveInclude(i Include) (bool, error) {
	if !slices.Contains(c.Include, i) {
		return false, nil
	}
	top := c.file.top()
	ti := keyIndex(top, "include")
	inc := slices.DeleteFunc(slices.Clone(c.Include), func(x Include) bool { return x == i })
	if len(inc) == 0 {
		return true, c.edit(func() error { return c.file.deleteEntry(top, ti) })
	}
	return true, c.edit(func() error {
		seq := includeNode(inc)
		seq.LineComment = top.Content[ti+1].LineComment
		top.Content[ti+1] = seq
		return c.file.setEntry(top, ti)
	})
}

func includeNode(includes []Include) *yaml.Node {
	seq := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Style: yaml.FlowStyle}
	for _, i := range includes {
		seq.Content = append(seq.Content, scalar(string(i)))
	}
	return seq
}

// Save writes the file when its bytes change.
func (c *Config) Save() error { return c.file.save() }

// layerTools gives the tools of the config with its needs names.
func (c *Config) layerTools() map[string]ToolSpec {
	tools := make(map[string]ToolSpec, len(c.Tools)+len(c.Needs))
	for n, s := range c.Tools {
		tools[n] = s
	}
	for _, n := range c.Needs {
		if _, ok := tools[n]; !ok {
			tools[n] = ToolSpec{}
		}
	}
	return tools
}

// edit runs one change of the text and reads the fields again.
func (c *Config) edit(change func() error) error {
	if err := change(); err != nil {
		return err
	}
	return c.decode()
}

func (c *Config) decode() error {
	f := c.file
	*c = Config{VersionMatch: MatchMinor, Tools: map[string]ToolSpec{}, file: f}
	top := f.top()
	for i := 0; i < len(top.Content); i += 2 {
		if err := c.decodeKey(top.Content[i], top.Content[i+1]); err != nil {
			return err
		}
	}
	if c.Version != 1 {
		return f.errorf(top, "version must be 1")
	}
	return nil
}

func (c *Config) decodeKey(k, v *yaml.Node) error {
	f := c.file
	switch k.Value {
	case "version":
		n, err := strconv.Atoi(v.Value)
		if err != nil || n != 1 {
			return f.errorf(v, "version %q: this build reads version 1", v.Value)
		}
		c.Version = n
	case "version_match":
		if err := Match(v.Value).Validate(); err != nil {
			return f.errorf(v, "%s", detail(err))
		}
		c.VersionMatch = Match(v.Value)
	case "auto_install":
		b, err := strconv.ParseBool(v.Value)
		if err != nil || v.Kind != yaml.ScalarNode {
			return f.errorf(v, "auto_install must be true or false")
		}
		c.AutoInstall = &b
	case "layers":
		return c.decodeLayers(v)
	case "include":
		return c.decodeInclude(v)
	case "needs":
		return c.decodeNeeds(v)
	case "tools", "instructions":
		return c.decodeSection(k.Value, v)
	case "projects":
		return f.errorf(k, "unknown key %q: a repository lists its tools in %s", k.Value, RepoFileName)
	default:
		return f.errorf(k, "unknown key %q", k.Value)
	}
	return nil
}

// decodeSection reads one section of the file: the tools mapping, or the
// instructions entry.
func (c *Config) decodeSection(key string, v *yaml.Node) error {
	if key == "tools" {
		return c.decodeTools(v)
	}
	c.Instructions = &InstructionSpec{}
	if err := c.Instructions.UnmarshalYAML(v); err != nil {
		return c.file.errorf(v, "%s", detail(err))
	}
	return nil
}

func (c *Config) decodeInclude(v *yaml.Node) error {
	f := c.file
	if v.Kind != yaml.SequenceNode {
		return f.errorf(v, "include must be a sequence of strings")
	}
	for _, n := range v.Content {
		if n.Kind != yaml.ScalarNode || n.Tag != "!!str" {
			return f.errorf(n, "include must be a string")
		}
		c.Include = append(c.Include, Include(n.Value))
	}
	return nil
}

func (c *Config) decodeNeeds(v *yaml.Node) error {
	f := c.file
	if v.Kind != yaml.SequenceNode {
		return f.errorf(v, "needs must be a sequence of tool names")
	}
	for _, n := range v.Content {
		if n.Kind != yaml.ScalarNode || n.Tag != "!!str" {
			return f.errorf(n, "needs must be a tool name")
		}
		if err := checkName(n.Value); err != nil {
			return f.errorf(n, "needs: %s", detail(err))
		}
		c.Needs = append(c.Needs, n.Value)
	}
	return nil
}

func (c *Config) decodeLayers(v *yaml.Node) error {
	var names []LayerName
	if err := v.Decode(&names); err != nil {
		return c.file.errorf(v, "layers: %v", err)
	}
	for _, n := range names {
		if !slices.Contains(layerNames(), n) {
			return c.file.errorf(v, "unknown layer %q", n)
		}
	}
	c.Layers = names
	return nil
}

func (c *Config) decodeTools(v *yaml.Node) error {
	f := c.file
	if v.Tag == "!!null" {
		return nil
	}
	if v.Kind != yaml.MappingNode {
		return f.errorf(v, "tools must be a mapping")
	}
	for i := 0; i < len(v.Content); i += 2 {
		k := v.Content[i]
		if err := checkName(k.Value); err != nil {
			return f.errorf(k, "tool name %q: use letters, digits and . _ @ + -, or @scope/name", k.Value)
		}
		spec, err := c.decodeTool(v.Content[i+1])
		if err != nil {
			return err
		}
		c.Tools[k.Value] = spec
	}
	return nil
}

func (c *Config) decodeTool(v *yaml.Node) (ToolSpec, error) {
	f := c.file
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
		case "state":
			spec.State = &StateSpec{}
			if err := val.Decode(spec.State); err != nil {
				return spec, f.errorf(val, "state: %v", err)
			}
		case "bins":
			if err := val.Decode(&spec.Bins); err != nil {
				return spec, f.errorf(val, "bins: %v", err)
			}
		case "version_match":
			if err := Match(val.Value).Validate(); err != nil {
				return spec, f.errorf(val, "%s", detail(err))
			}
			spec.VersionMatch = Match(val.Value)
		default:
			ok, err := c.decodeToolPart(&spec, k.Value, val)
			if err != nil {
				return spec, err
			}
			if ok {
				continue
			}
			return spec, f.errorf(k, "unknown key %q in a tool entry", k.Value)
		}
	}
	return spec, nil
}

func (c *Config) decodeToolPart(spec *ToolSpec, key string, val *yaml.Node) (bool, error) {
	f := c.file
	switch key {
	case "skills":
		spec.Skills = &SkillSpec{}
		if err := spec.Skills.UnmarshalYAML(val); err != nil {
			return true, f.errorf(val, "skills: %s", detail(err))
		}
	case "login":
		seq, err := stringList(val)
		if err != nil {
			return true, f.errorf(val, "login: %s", detail(err))
		}
		spec.Login = seq
	case "check":
		seq, err := stringList(val)
		if err != nil {
			return true, f.errorf(val, "check: %s", detail(err))
		}
		spec.Check = seq
	case "mcp":
		spec.MCP = &MCPSpec{}
		if err := val.Decode(spec.MCP); err != nil {
			return true, f.errorf(val, "mcp: %s", detail(err))
		}
	default:
		return false, nil
	}
	return true, nil
}

func (c *Config) setToolPart(tool, key string, node *yaml.Node, fresh func() *yaml.Node) (bool, error) {
	top := c.file.top()
	ti := keyIndex(top, "tools")
	if ti < 0 {
		tools := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{scalar(tool), fresh()}}
		return true, c.edit(func() error { return c.file.appendTop(scalar("tools"), tools) })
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
		if !setKey(entry, key, node) {
			return false, nil
		}
		return true, c.edit(func() error { return c.file.setEntry(tools, i) })
	}
	v := fresh()
	if len(tools.Content) == 0 || tools.Style == yaml.FlowStyle {
		tools.Content = append(tools.Content, scalar(tool), v)
		return true, c.edit(func() error { return c.file.setEntry(top, ti) })
	}
	return true, c.edit(func() error { return c.file.appendEntry(tools, scalar(tool), v) })
}

// mergeSpec sets the fields of spec that are not empty into the entry node
// v. It gives true when v changes.
func mergeSpec(v *yaml.Node, spec ToolSpec) bool {
	var fields []*yaml.Node
	if spec.From != "" {
		fields = append(fields, scalar("from"), scalar(string(spec.From)))
	}
	if spec.State != nil {
		fields = append(fields, scalar("state"), spec.State.node())
	}
	if len(spec.Bins) > 0 {
		seq := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Style: yaml.FlowStyle}
		for _, b := range spec.Bins {
			seq.Content = append(seq.Content, scalar(b))
		}
		fields = append(fields, scalar("bins"), seq)
	}
	if spec.VersionMatch != "" {
		fields = append(fields, scalar("version_match"), scalar(string(spec.VersionMatch)))
	}
	if spec.Skills != nil {
		fields = append(fields, scalar("skills"), spec.Skills.node())
	}
	if len(spec.Login) > 0 {
		fields = append(fields, scalar("login"), stringSeq(spec.Login))
	}
	if len(spec.Check) > 0 {
		fields = append(fields, scalar("check"), stringSeq(spec.Check))
	}
	if spec.MCP != nil {
		fields = append(fields, scalar("mcp"), spec.MCP.node())
	}
	changed := false
	for i := 0; i < len(fields); i += 2 {
		if v.Kind != yaml.MappingNode {
			*v = yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		}
		if setKey(v, fields[i].Value, fields[i+1]) {
			changed = true
		}
	}
	return changed
}

func loopbackHost(h string) bool {
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func stringSeq(vals []string) *yaml.Node {
	seq := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Style: yaml.FlowStyle}
	for _, v := range vals {
		seq.Content = append(seq.Content, scalar(v))
	}
	return seq
}

func stringList(n *yaml.Node) ([]string, error) {
	if n.Kind != yaml.SequenceNode || len(n.Content) == 0 {
		return nil, fmt.Errorf("must be a list of strings")
	}
	out := make([]string, 0, len(n.Content))
	for _, v := range n.Content {
		if v.Kind != yaml.ScalarNode || v.Tag != "!!str" {
			return nil, fmt.Errorf("must be a string")
		}
		out = append(out, v.Value)
	}
	return out, nil
}

func checkName(name string) error {
	if !toolName.MatchString(name) {
		return fmt.Errorf("%w: tool name %q: use letters, digits and . _ @ + -, or @scope/name", ErrInvalid, name)
	}
	return nil
}

// setKey sets key in mapping m. It gives false when the value is the same.
func setKey(m *yaml.Node, key string, v *yaml.Node) bool {
	i := keyIndex(m, key)
	if i < 0 {
		m.Content = append(m.Content, scalar(key), v)
		return true
	}
	if sameNode(m.Content[i+1], v) {
		return false
	}
	v.LineComment = m.Content[i+1].LineComment
	m.Content[i+1] = v
	return true
}

func sameNode(a, b *yaml.Node) bool {
	if a.Kind != b.Kind || a.Value != b.Value || len(a.Content) != len(b.Content) {
		return false
	}
	for i := range a.Content {
		if !sameNode(a.Content[i], b.Content[i]) {
			return false
		}
	}
	return true
}

func keyIndex(m *yaml.Node, key string) int {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return i
		}
	}
	return -1
}

func scalar(v string) *yaml.Node { return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: v} }

// decodeKnown decodes n into v and fails on an unknown key.
func decodeKnown(n *yaml.Node, v any) error {
	b, err := yaml.Marshal(n)
	if err != nil {
		return err
	}
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	return dec.Decode(v)
}

// detail is the text of an ErrInvalid error with no prefix.
func detail(err error) string { return strings.TrimPrefix(err.Error(), ErrInvalid.Error()+": ") }
