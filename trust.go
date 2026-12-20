package toolbed

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/trebi-ai/agent-toolbed/internal/filelock"
)

// Trust gives the path of the trust record of this machine.
func (h Home) Trust() string { return filepath.Join(h.dir, "trust.json") }

// TrustedRepo is one trusted repository: each skill name with the source
// that the user trusted, and each tool of its file with the tool source
// that the user trusted. For a command skill source the value is
// "command:" followed by the argv joined with spaces.
type TrustedRepo struct {
	Root   string                 `json:"root"`
	Skills map[string]SkillSource `json:"skills"`
	Tools  map[string]Source      `json:"tools,omitempty"`
	At     time.Time              `json:"at"`
}

type trustDoc struct {
	Repos []TrustedRepo `json:"repos"`
}

// Trust is the trust record of this machine.
type Trust struct {
	path  string
	repos map[string]TrustedRepo
}

// LoadTrust reads the trust record at path. A missing file gives an empty
// record.
func LoadTrust(path string) (*Trust, error) {
	t := &Trust{path: path, repos: map[string]TrustedRepo{}}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return t, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	if strings.TrimSpace(string(data)) == "" {
		return t, nil
	}
	var doc trustDoc
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	for _, r := range doc.Repos {
		if r.Root == "" {
			continue
		}
		r.Root = filepath.Clean(r.Root)
		t.repos[r.Root] = r
	}
	return t, nil
}

// Allows is true when the user trusted root for skill with src.
func (t *Trust) Allows(root, skill string, src SkillSource) bool {
	if t == nil {
		return false
	}
	r, ok := t.repos[filepath.Clean(root)]
	if !ok {
		return false
	}
	s, ok := r.Skills[skill]
	return ok && s == src
}

// AllowsTool is true when the user trusted root for tool with src.
func (t *Trust) AllowsTool(root, tool string, src Source) bool {
	if t == nil {
		return false
	}
	r, ok := t.repos[filepath.Clean(root)]
	if !ok {
		return false
	}
	s, ok := r.Tools[tool]
	return ok && s == src
}

// Set adds or replaces the record of r.Root.
func (t *Trust) Set(r TrustedRepo) {
	r.Root = filepath.Clean(r.Root)
	if r.At.IsZero() {
		r.At = time.Now()
	}
	if r.Skills == nil {
		r.Skills = map[string]SkillSource{}
	}
	t.repos[r.Root] = r
}

// Drop removes the record of root and reports whether it was there.
func (t *Trust) Drop(root string) bool {
	root = filepath.Clean(root)
	if _, ok := t.repos[root]; !ok {
		return false
	}
	delete(t.repos, root)
	return true
}

// Save writes the trust record with mode 0600.
func (t *Trust) Save() error {
	doc := trustDoc{}
	for _, root := range slices.Sorted(maps.Keys(t.repos)) {
		doc.Repos = append(doc.Repos, t.repos[root])
	}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return fmt.Errorf("save %s: %w", t.path, err)
	}
	data = append(data, '\n')
	if err := os.MkdirAll(filepath.Dir(t.path), 0o700); err != nil {
		return fmt.Errorf("make %s: %w", filepath.Dir(t.path), err)
	}
	if err := writeFileMode(t.path, data, 0o600); err != nil {
		return fmt.Errorf("save %s: %w", t.path, err)
	}
	return nil
}

// has reports whether the record of root is there.
func (t *Trust) has(root string) bool {
	_, ok := t.repos[filepath.Clean(root)]
	return ok
}

// TrustOptions configures TrustRepo.
type TrustOptions struct {
	Revoke bool
	DryRun bool
}

// TrustSkill is one skill of a repository and its trust state.
type TrustSkill struct {
	Tool    string `json:"tool"`
	Skill   string `json:"skill"`
	Source  string `json:"source"`
	Trusted bool   `json:"trusted"`
}

// TrustTool is one tool source of a repository and its trust state.
type TrustTool struct {
	Tool    string `json:"tool"`
	Source  string `json:"source"`
	Trusted bool   `json:"trusted"`
}

// TrustResult is the trust state of one repository: its skills and its
// tool sources.
type TrustResult struct {
	Root    string       `json:"root"`
	Skills  []TrustSkill `json:"skills"`
	Tools   []TrustTool  `json:"tools"`
	Revoked bool         `json:"revoked,omitempty"`
}

// repoTrust is the trust state of one repository: the record of this
// machine and each skill and each tool source that its file names.
type repoTrust struct {
	root   string
	trust  *Trust
	skills []repoSkillDecl
	tools  []TrustTool
}

// loadRepoTrust reads the trust state of the repository of the work folder.
func (b *Bed) loadRepoTrust() (*repoTrust, error) {
	root := filepath.Dir(b.repoPath)
	r := &repoTrust{root: root, tools: b.repoSourceDecls(b.repo), skills: b.repoSkillDecls(root, b.repo)}
	var err error
	if r.trust, err = LoadTrust(b.home.Trust()); err != nil {
		return nil, err
	}
	return r, nil
}

// untrustedSkills gives each skill whose source the person did not trust.
func (r *repoTrust) untrustedSkills() []repoSkillDecl {
	var out []repoSkillDecl
	for _, d := range r.skills {
		if !r.trust.Allows(r.root, d.Name, d.Source) {
			out = append(out, d)
		}
	}
	return out
}

// untrustedTools gives each tool source that the person did not trust.
func (r *repoTrust) untrustedTools() []TrustTool {
	var out []TrustTool
	for _, d := range r.tools {
		if !r.trust.AllowsTool(r.root, d.Tool, Source(d.Source)) {
			out = append(out, d)
		}
	}
	return out
}

// question gives the question of the repository for the skills and the
// tool sources that are not trusted.
func (r *repoTrust) question(b *Bed) Question {
	skills, tools := r.untrustedSkills(), r.untrustedTools()
	var wants []string
	if len(tools) > 0 {
		wants = append(wants, fmt.Sprintf("%d tool sources", len(tools)))
	}
	if len(skills) > 0 {
		wants = append(wants, fmt.Sprintf("%d skills", len(skills)))
	}
	return Question{Kind: AskTrustRepo, Subject: r.root,
		Text:   fmt.Sprintf("Trust the %s that %s asks for?", strings.Join(wants, " and "), b.tilde(r.root)),
		Detail: trustDetail(tools, skills)}
}

// repoSkillDecl is one skill that a repository file declares.
type repoSkillDecl struct {
	Tool     string
	Name     string
	Source   SkillSource
	Command  []string
	Spec     SkillSpec
	LocalDir string
}

// trustSource gives the value that the trust record keeps for a skill spec.
func trustSource(s SkillSpec) SkillSource {
	if s.Kind() == SkillCommand {
		return SkillSource("command:" + strings.Join(s.Command, " "))
	}
	return s.From
}

// defaultSkillName gives the name of a source when the store has no copy.
func defaultSkillName(tool string, s SkillSpec) string {
	switch s.Kind() {
	case SkillLocal:
		if p, ok := s.From.Local("", ""); ok {
			return filepath.Base(p)
		}
	case SkillGitHub:
		if _, repo, path, _, ok := s.From.GitHub(); ok && path != "" {
			return filepath.Base(path)
		} else if ok {
			return repo
		}
	case SkillOwn:
		return tool
	}
	return tool
}

// repoSkillDecls lists the skills of a repository file with their sources.
// For a local folder it scans the folder. For a git or command source it
// reads the skill names of the lock entry, else the default name.
func (b *Bed) repoSkillDecls(root string, r *RepoFile) []repoSkillDecl {
	var out []repoSkillDecl
	if r == nil {
		return out
	}
	for _, tool := range slices.Sorted(maps.Keys(r.Tools)) {
		spec := r.Tools[tool]
		if spec.Skills == nil {
			continue
		}
		s := *spec.Skills
		src := trustSource(s)
		if s.Kind() == SkillLocal {
			dir, ok := s.From.Local(b.env.Home, root)
			if !ok {
				out = append(out, repoSkillDecl{Tool: tool, Name: defaultSkillName(tool, s), Source: src, Spec: s})
				continue
			}
			skills, err := scanSkillDir(dir, filepath.Base(dir), "")
			if err != nil {
				out = append(out, repoSkillDecl{Tool: tool, Name: filepath.Base(dir), Source: src, Spec: s, LocalDir: dir})
				continue
			}
			for _, f := range skills {
				out = append(out, repoSkillDecl{Tool: tool, Name: f.name, Source: src, Spec: s, LocalDir: f.dir})
			}
			continue
		}
		e, _ := b.lock.Entry(tool)
		variantVals := map[string]bool{}
		for _, v := range s.For {
			variantVals[v] = true
		}
		var names []string
		for _, n := range slices.Sorted(maps.Keys(e.Skills)) {
			if !variantVals[n] {
				names = append(names, n)
			}
		}
		if len(names) == 0 {
			names = []string{defaultSkillName(tool, s)}
		}
		for _, n := range names {
			out = append(out, repoSkillDecl{Tool: tool, Name: n, Source: src, Command: s.Command, Spec: s})
		}
	}
	return out
}

// trustDetail gives one line for each tool source and each skill: the
// name, the source, and the command line of a command source.
func trustDetail(tools []TrustTool, decls []repoSkillDecl) []string {
	lines := make([]string, 0, len(tools)+len(decls))
	for _, d := range tools {
		lines = append(lines, fmt.Sprintf("tool %s  %s", d.Tool, d.Source))
	}
	for _, d := range decls {
		line := fmt.Sprintf("%s  %s", d.Name, d.Source)
		if len(d.Command) > 0 {
			line += "  " + strings.Join(d.Command, " ")
		}
		lines = append(lines, line)
	}
	return lines
}

// repoSourceDecls gives each tool source of a repository file, by tool
// name in order.
func (b *Bed) repoSourceDecls(r *RepoFile) []TrustTool {
	var out []TrustTool
	if r == nil {
		return out
	}
	for _, tool := range slices.Sorted(maps.Keys(r.Tools)) {
		if src := r.Tools[tool].From; src != "" {
			out = append(out, TrustTool{Tool: tool, Source: string(src)})
		}
	}
	return out
}

// askRepoTrust asks the question of the repository. It gives false when
// the person says no or has no terminal.
func (b *Bed) askRepoTrust(ctx context.Context, r *repoTrust) bool {
	ok, _ := b.confirm(ctx, r.question(b)) // no terminal or a failed question is a no
	return ok
}

// saveRepoTrust records each skill and each tool source of the file of r.
// The caller holds the write lock.
func (b *Bed) saveRepoTrust(r *repoTrust) error {
	t, err := LoadTrust(b.home.Trust())
	if err != nil {
		return err
	}
	applyTrust(t, r.root, r.skills, r.tools, false)
	return t.Save()
}

// trustRepoSources asks the question of the repository when a tool of set
// has a source in the repository file that the person did not trust. A dry
// run asks nothing. It adds the note of a source that is not trusted to
// warnings and sends it as an event. Refused is true after a no: the tools
// then keep no source. The question comes before the write lock of a
// command, so the record takes that lock alone.
func (b *Bed) trustRepoSources(ctx context.Context, command string, dry bool, set Set, warnings *[]string) (refused bool, err error) {
	if b.repo == nil || b.repoPath == "" || len(b.repoSourceDecls(b.repo)) == 0 {
		return false, nil
	}
	r, err := b.loadRepoTrust()
	if err != nil {
		return false, err
	}
	tools := r.untrustedTools()
	if !slices.ContainsFunc(tools, func(d TrustTool) bool { _, ok := set.Lookup(d.Tool); return ok }) {
		return false, nil
	}
	note := fmt.Sprintf("this repository asks for %d tool sources. Run: %s trust", len(tools), b.name)
	asked := !dry && !b.readOnly
	if !asked || !b.askRepoTrust(ctx, r) {
		*warnings = append(*warnings, note)
		b.emit(Event{Kind: EventNote, Command: command, Part: PartCommands, Text: note})
		return asked, nil
	}
	unlock, err := filelock.Acquire(ctx, filepath.Join(b.home.Cache(), "write.lock"))
	if err != nil {
		return false, err
	}
	serr := b.saveRepoTrust(r)
	_ = unlock.Release() // nothing to report after the change
	return false, serr
}

// TrustRepo records or drops the trust of the skills and the tool sources
// of the repository at root. A dry run gives the state that is there now
// and writes nothing.
func (b *Bed) TrustRepo(ctx context.Context, root string, o TrustOptions) (TrustResult, error) {
	if err := b.writable(); err != nil {
		return TrustResult{}, err
	}
	repoRoot, path, err := b.trustRoot(root)
	if err != nil {
		return TrustResult{}, err
	}
	if !o.DryRun {
		l, err := filelock.Acquire(ctx, filepath.Join(b.home.Cache(), "write.lock"))
		if err != nil {
			return TrustResult{}, err
		}
		defer func() { _ = l.Release() }() // nothing to report after the change
	}
	rf, err := LoadRepoFile(path)
	if err != nil {
		return TrustResult{}, err
	}
	r := &repoTrust{root: repoRoot, skills: b.repoSkillDecls(repoRoot, rf), tools: b.repoSourceDecls(rf)}
	if r.trust, err = LoadTrust(b.home.Trust()); err != nil {
		return TrustResult{}, err
	}
	if o.DryRun {
		res := trustResult(r)
		res.Revoked = o.Revoke && r.trust.has(repoRoot)
		return res, nil
	}
	revoked := applyTrust(r.trust, repoRoot, r.skills, r.tools, o.Revoke)
	if err := r.trust.Save(); err != nil {
		return TrustResult{}, err
	}
	res := trustResult(r)
	res.Revoked = revoked
	return res, nil
}

// trustRoot finds the repository root and file of root.
func (b *Bed) trustRoot(root string) (string, string, error) {
	if root == "" {
		root = b.workDir
	}
	if root == "" {
		return "", "", ErrNoRepository
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", "", fmt.Errorf("trust %s: %w", root, err)
	}
	path, ok, err := FindRepoFile(abs, b.env.Home)
	if err != nil {
		return "", "", err
	}
	if path == "" || !ok {
		return "", "", ErrNoRepository
	}
	return filepath.Dir(path), path, nil
}

// applyTrust sets or drops the trust record of root and gives the revoke
// result.
func applyTrust(t *Trust, root string, decls []repoSkillDecl, tools []TrustTool, revoke bool) bool {
	if revoke {
		return t.Drop(root)
	}
	r := TrustedRepo{Root: root, Skills: map[string]SkillSource{}, Tools: map[string]Source{}, At: time.Now()}
	for _, d := range decls {
		r.Skills[d.Name] = d.Source
	}
	for _, d := range tools {
		r.Tools[d.Tool] = Source(d.Source)
	}
	t.Set(r)
	return false
}

// trustResult gives the trust state of r as its record has it now.
func trustResult(r *repoTrust) TrustResult {
	res := TrustResult{Root: r.root, Skills: []TrustSkill{}, Tools: []TrustTool{}}
	for _, d := range r.skills {
		res.Skills = append(res.Skills, TrustSkill{Tool: d.Tool, Skill: d.Name,
			Source: string(d.Source), Trusted: r.trust.Allows(r.root, d.Name, d.Source)})
	}
	for _, d := range r.tools {
		d.Trusted = r.trust.AllowsTool(r.root, d.Tool, Source(d.Source))
		res.Tools = append(res.Tools, d)
	}
	return res
}
