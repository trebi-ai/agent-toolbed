package toolbed

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/trebi-ai/agent-toolbed/setpack"
)

// ExportOptions configures Export. Tools picks named tools, From reads a
// config file, and empty picks yours and its includes. YAML writes one
// text file when no skill must travel as files.
type ExportOptions struct {
	Tools  []string
	From   string
	Name   string
	YAML   bool
	DryRun bool
}

// SkillTravel names how a skill travels in a set.
type SkillTravel string

// The kinds of skill travel.
const (
	TravelCommand SkillTravel = "command"
	TravelGit     SkillTravel = "git"
	TravelCopy    SkillTravel = "copy"
	TravelLeft    SkillTravel = "left_out"
)

// ExportedSkill is one skill part in an ExportReport.
type ExportedSkill struct {
	Tool   string             `json:"tool"`
	Name   string             `json:"name"`
	Travel SkillTravel        `json:"travel"`
	Copy   *setpack.SkillCopy `json:"copy,omitempty"`
	Note   string             `json:"note,omitempty"`
}

// ExportReport is what Export gives and the JSON of export --json.
type ExportReport struct {
	Name   string          `json:"name"`
	Tools  []string        `json:"tools"`
	Skills []ExportedSkill `json:"skills,omitempty"`
	MCP    []string        `json:"mcp,omitempty"`
	Logins []string        `json:"logins,omitempty"`
	Notes  []string        `json:"notes,omitempty"`
	SHA256 string          `json:"sha256,omitempty"`
	Bytes  int64           `json:"bytes,omitempty"`
}

type pickedTool struct {
	name string
	spec ToolSpec
	base string
}

type copyJob struct {
	name string
	src  string
}

// Export writes a set to w: the entries, the lock, and the copies of the
// skills that have no public source. It asks before it copies each such
// skill. A set holds no logins, tokens, state, or binaries.
func (b *Bed) Export(ctx context.Context, o ExportOptions, w io.Writer) (ExportReport, error) {
	var rep ExportReport
	if o.Name != "" && !setName.MatchString(o.Name) {
		return rep, fmt.Errorf("%w: set name %q: use lowercase letters, digits and -", ErrInvalid, o.Name)
	}
	rep.Name = o.Name
	picked, err := b.exportPick(o)
	if err != nil {
		return rep, err
	}
	if o.YAML {
		for _, p := range picked {
			if p.spec.Skills != nil && (p.spec.Skills.Kind() == SkillOwn || p.spec.Skills.Kind() == SkillLocal) {
				return rep, fmt.Errorf("%w: %s must travel as files; leave out --yaml", ErrInvalid, p.name)
			}
		}
	}
	specs, jobs, err := b.exportEntries(ctx, picked, &rep)
	if err != nil {
		return rep, err
	}
	data, err := b.exportBytes(specs, rep.Tools, jobs, o)
	if err != nil {
		return rep, err
	}
	if o.DryRun {
		return rep, nil
	}
	if _, err := w.Write(data); err != nil {
		return rep, fmt.Errorf("export: write: %w", err)
	}
	rep.Bytes = int64(len(data))
	rep.SHA256 = setDigest(data)
	b.emit(Event{Kind: EventSetExport, Command: "export",
		Text: fmt.Sprintf("set %s: %d tools, %d skills", rep.Name, len(rep.Tools), len(rep.Skills))})
	return rep, nil
}

// ExportName gives the set name of an output file. It cuts .toolbed.tgz
// or .toolbed.yaml, and gives empty for a name that does not match the
// set name rule.
func (b *Bed) ExportName(output string) string {
	name := filepath.Base(output)
	for _, suffix := range []string{".toolbed.tgz", ".toolbed.yaml"} {
		if strings.HasSuffix(name, suffix) {
			name = strings.TrimSuffix(name, suffix)
			break
		}
	}
	if !setName.MatchString(name) {
		return ""
	}
	return name
}

// LintPortable gives the findings of a config that can travel. A local
// skill with an absolute or ~/ path is a problem; an absolute include and
// a state path outside ~/ are notes.
func LintPortable(c *Config) []Finding {
	if c == nil {
		return nil
	}
	var out []Finding
	for _, name := range slices.Sorted(maps.Keys(c.Tools)) {
		spec := c.Tools[name]
		if spec.Skills == nil || spec.Skills.Kind() != SkillLocal {
			continue
		}
		p := strings.TrimPrefix(string(spec.Skills.From), "local:")
		if strings.HasPrefix(p, "/") || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
			out = append(out, Finding{Area: "portable", Level: LevelProblem, Subject: name, Text: "copy it with export"})
		}
	}
	for _, inc := range c.Include {
		p := string(inc)
		if filepath.IsAbs(p) || strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\`) {
			out = append(out, Finding{Area: "portable", Level: LevelNote,
				Subject: p, Text: "the include is an absolute path: " + p})
		}
	}
	for _, name := range slices.Sorted(maps.Keys(c.Tools)) {
		spec := c.Tools[name]
		if spec.State == nil || strings.HasPrefix(spec.State.Path, "~/") {
			continue
		}
		out = append(out, Finding{Area: "portable", Level: LevelNote, Subject: name,
			Text: "the state path is outside ~/: " + spec.State.Path})
	}
	return out
}

func (b *Bed) exportEntries(ctx context.Context, picked []pickedTool, rep *ExportReport) (map[string]ToolSpec, []copyJob, error) {
	specs := map[string]ToolSpec{}
	var jobs []copyJob
	for _, p := range picked {
		spec, ex, job, err := b.exportOne(ctx, p)
		if err != nil {
			return nil, nil, err
		}
		rep.Tools = append(rep.Tools, p.name)
		if spec.MCP != nil {
			rep.MCP = append(rep.MCP, p.name)
		}
		if needsLogin(spec) {
			rep.Logins = append(rep.Logins, p.name)
		}
		if ex != nil {
			rep.Skills = append(rep.Skills, *ex)
		}
		if job != nil {
			jobs = append(jobs, *job)
		}
		specs[p.name] = spec
	}
	for _, f := range LintPortable(&Config{Tools: specs}) {
		rep.Notes = append(rep.Notes, findingNote(f))
	}
	return specs, jobs, nil
}

func (b *Bed) exportOne(ctx context.Context, p pickedTool) (ToolSpec, *ExportedSkill, *copyJob, error) {
	spec := p.spec
	if spec.Skills == nil {
		return spec, nil, nil, nil
	}
	s := *spec.Skills
	spec.Skills = &s
	ex, job, err := b.exportSkill(ctx, p, &spec)
	if err != nil {
		return spec, nil, nil, err
	}
	return spec, ex, job, nil
}

func (b *Bed) exportSkill(ctx context.Context, p pickedTool, spec *ToolSpec) (*ExportedSkill, *copyJob, error) {
	name := p.name
	switch spec.Skills.Kind() {
	case SkillCommand:
		ex := &ExportedSkill{Tool: name, Name: name, Travel: TravelCommand}
		if e, ok := b.lock.Entry(name); !ok || e.Source == "" {
			ex.Note = fmt.Sprintf("the receiver gets this skill only after a manual install of %s", name)
		}
		return ex, nil, nil
	case SkillGitHub, SkillSet:
		return &ExportedSkill{Tool: name, Name: name, Travel: TravelGit}, nil, nil
	case SkillOwn:
		return b.exportCopySkill(ctx, p, spec, b.SkillStore().Path(name))
	case SkillLocal:
		src, ok := spec.Skills.From.Local(b.env.Home, p.base)
		if !ok {
			return nil, nil, fmt.Errorf("%w: skill source %q", ErrInvalid, spec.Skills.From)
		}
		return b.exportCopySkill(ctx, p, spec, src)
	}
	return nil, nil, fmt.Errorf("%w: skill source %q", ErrInvalid, spec.Skills.From)
}

func (b *Bed) exportCopySkill(ctx context.Context, p pickedTool, spec *ToolSpec, src string) (*ExportedSkill, *copyJob, error) {
	name := p.name
	cp, err := skillStats(name, src)
	if err != nil {
		return nil, nil, err
	}
	q := Question{
		Kind:    AskCopySkill,
		Subject: name,
		Text: fmt.Sprintf("%s: on this machine only, %d files, %s. Copy it into the set?",
			name, cp.Files, kbText(cp.Bytes)),
		Default: true,
	}
	yes, err := b.confirm(ctx, q)
	if err != nil {
		return nil, nil, err
	}
	if !yes {
		spec.Skills = nil
		return &ExportedSkill{Tool: name, Name: name, Travel: TravelLeft,
			Note: "left out of the set; the skill is on this machine only"}, nil, nil
	}
	spec.Skills.From = SkillSource("set:" + name)
	spec.Skills.Command = nil
	return &ExportedSkill{Tool: name, Name: name, Travel: TravelCopy, Copy: &cp},
		&copyJob{name: name, src: src}, nil
}

func skillStats(name, src string) (setpack.SkillCopy, error) {
	root := filepath.Clean(src)
	if _, err := os.Stat(root); err != nil {
		return setpack.SkillCopy{}, fmt.Errorf("%w: skill %s: %w", ErrNotFound, name, err)
	}
	out := setpack.SkillCopy{Name: name}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == root {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		if d.Name() == ".git" || d.Name() == "node_modules" || d.Name() == ".DS_Store" {
			out.Skipped = append(out.Skipped, filepath.ToSlash(rel))
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		out.Files++
		if fi.Mode().IsRegular() {
			out.Bytes += fi.Size()
		}
		return nil
	})
	if err != nil {
		return setpack.SkillCopy{}, fmt.Errorf("read %s: %w", src, err)
	}
	return out, nil
}

func kbText(n int64) string {
	return fmt.Sprintf("%d KB", (n+1023)/1024)
}

func needsLogin(spec ToolSpec) bool {
	if len(spec.Login) > 0 {
		return true
	}
	if spec.MCP == nil {
		return false
	}
	return spec.MCP.Auth == MCPAuthOAuth || spec.MCP.Auth == MCPAuthBearer || len(spec.MCP.Env) > 0
}

func findingNote(f Finding) string {
	if f.Subject != "" {
		return f.Subject + ": " + f.Text
	}
	return f.Text
}

func (b *Bed) exportPick(o ExportOptions) ([]pickedTool, error) {
	switch {
	case o.From != "":
		return b.pickFrom(o.From, o.Tools)
	case len(o.Tools) > 0:
		return b.pickTools(o.Tools)
	default:
		return b.pickAll(), nil
	}
}

func (b *Bed) pickTools(names []string) ([]pickedTool, error) {
	seen := map[string]bool{}
	var out []pickedTool
	for _, name := range names {
		if seen[name] {
			continue
		}
		seen[name] = true
		d, ok := b.Set().Lookup(name)
		if !ok {
			return nil, fmt.Errorf("%w: tool %s is not declared", ErrNotFound, name)
		}
		out = append(out, pickedTool{name: name, spec: d.Spec, base: d.Base})
	}
	slices.SortFunc(out, func(a, b pickedTool) int { return strings.Compare(a.name, b.name) })
	return out, nil
}

func (b *Bed) pickAll() []pickedTool {
	names := map[string]bool{}
	for _, l := range b.allLayers() {
		if l.Name != LayerYours && l.Name != LayerInclude {
			continue
		}
		for n := range l.Tools {
			names[n] = true
		}
	}
	var out []pickedTool
	for _, name := range slices.Sorted(maps.Keys(names)) {
		if d, ok := b.Set().Lookup(name); ok {
			out = append(out, pickedTool{name: name, spec: d.Spec, base: d.Base})
		}
	}
	return out
}

func (b *Bed) pickFrom(file string, only []string) ([]pickedTool, error) {
	p := file
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		p = filepath.Join(b.env.Home, filepath.FromSlash(rest))
	} else if !filepath.IsAbs(p) && b.workDir != "" {
		p = filepath.Join(b.workDir, p)
	}
	p = absPath(p)
	if _, err := os.Stat(p); errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: config file %s", ErrNotFound, file)
	} else if err != nil {
		return nil, fmt.Errorf("read %s: %w", file, err)
	}
	layers, declared, err := b.fromLayers(p, "", map[string]bool{})
	if err != nil {
		return nil, err
	}
	set := Merge(layers...)
	var out []pickedTool
	for _, d := range set.Tools() {
		name := d.Name
		if declared[name] {
			out = append(out, pickedTool{name: name, spec: d.Spec, base: d.Base})
			continue
		}
		md, ok := b.Set().Lookup(name)
		if !ok {
			return nil, fmt.Errorf("%w: tool %s is not declared", ErrNotFound, name)
		}
		out = append(out, pickedTool{name: name, spec: md.Spec, base: md.Base})
	}
	if len(only) > 0 {
		out, err = filterPicked(out, only)
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func filterPicked(in []pickedTool, only []string) ([]pickedTool, error) {
	want := map[string]bool{}
	for _, n := range only {
		want[n] = true
	}
	var out []pickedTool
	for _, p := range in {
		if want[p.name] {
			out = append(out, p)
			delete(want, p.name)
		}
	}
	for _, n := range only {
		if want[n] {
			return nil, fmt.Errorf("%w: tool %s is not declared", ErrNotFound, n)
		}
	}
	return out, nil
}

func (b *Bed) fromLayers(file, parent string, seen map[string]bool) ([]Layer, map[string]bool, error) {
	file = absPath(file)
	if seen[file] {
		return nil, map[string]bool{}, nil
	}
	seen[file] = true
	c, err := LoadConfig(file)
	if err != nil {
		return nil, nil, err
	}
	declared := map[string]bool{}
	for n := range c.Tools {
		declared[n] = true
	}
	layer := Layer{Name: LayerYours, Path: file, Tools: c.layerTools()}
	if parent != "" {
		layer.Name, layer.Parent = LayerInclude, parent
	}
	layers := []Layer{layer}
	for _, inc := range c.Include {
		child, err := inc.Resolve(filepath.Dir(file), b.env.Home, b.home.Sets())
		if err != nil {
			return nil, nil, err
		}
		child = absPath(child)
		if _, err := os.Stat(child); errors.Is(err, fs.ErrNotExist) {
			return nil, nil, fmt.Errorf("%w: include %s", ErrNotFound, child)
		} else if err != nil {
			return nil, nil, fmt.Errorf("read %s: %w", child, err)
		}
		cl, cd, err := b.fromLayers(child, file, seen)
		if err != nil {
			return nil, nil, err
		}
		layers = append(layers, cl...)
		for n := range cd {
			declared[n] = true
		}
	}
	return layers, declared, nil
}

func (b *Bed) exportBytes(specs map[string]ToolSpec, tools []string, jobs []copyJob, o ExportOptions) ([]byte, error) {
	if o.YAML {
		return b.exportYAML(specs, tools)
	}
	return b.exportTar(specs, tools, jobs, o.Name)
}

func (b *Bed) exportNode(specs map[string]ToolSpec) *yaml.Node {
	top := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	top.Content = append(top.Content, scalar("version"), &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: "1"})
	tools := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	for _, name := range slices.Sorted(maps.Keys(specs)) {
		v := &yaml.Node{}
		mergeSpec(v, specs[name])
		if v.Kind == 0 {
			v = &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null"}
		}
		tools.Content = append(tools.Content, scalar(name), v)
	}
	top.Content = append(top.Content, scalar("tools"), tools)
	return top
}

func encodeYAMLNode(n *yaml.Node) ([]byte, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(n); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func (b *Bed) exportYAML(specs map[string]ToolSpec, tools []string) ([]byte, error) {
	top := b.exportNode(specs)
	lock, err := b.LockText(tools)
	if err != nil {
		return nil, err
	}
	var node yaml.Node
	if err := yaml.Unmarshal(lock, &node); err != nil {
		return nil, fmt.Errorf("encode lock: %w", err)
	}
	if len(node.Content) > 0 {
		top.Content = append(top.Content, scalar("lock"), node.Content[0])
	}
	return encodeYAMLNode(top)
}

func (b *Bed) exportTar(specs map[string]ToolSpec, tools []string, jobs []copyJob, name string) ([]byte, error) {
	cfgNode := b.exportNode(specs)
	cfg, err := encodeYAMLNode(cfgNode)
	if err != nil {
		return nil, fmt.Errorf("encode config: %w", err)
	}
	lock, err := b.LockText(tools)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	w := setpack.NewWriter(&buf)
	if err := w.AddFile(setpack.ConfigName, cfg, 0o644); err != nil {
		return nil, err
	}
	if err := w.AddFile(setpack.LockName, lock, 0o644); err != nil {
		return nil, err
	}
	for _, j := range jobs {
		if _, err := w.AddDir(j.name, j.src); err != nil {
			return nil, err
		}
	}
	if err := w.Close(setpack.Manifest{Format: setpack.Format, Name: name,
		Created: time.Now().UTC().Truncate(time.Second), ToolbedVersion: b.build}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func setDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}
