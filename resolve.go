package toolbed

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/trebi-ai/agent-toolbed/harness"
	"github.com/trebi-ai/agent-toolbed/internal/filelock"
	"github.com/trebi-ai/agent-toolbed/internal/mise"
	"github.com/trebi-ai/agent-toolbed/manager"
)

// Action is what Sync does for one tool on this machine.
type Action string

// Step is the plan for one tool. Close is true when the system manager
// gives another version than the lock. Argv is the command of a system or
// needs_root step.
type Step struct {
	Tool    string   `json:"tool"`
	Action  Action   `json:"action"`
	Version string   `json:"version,omitempty"`
	Source  Source   `json:"source,omitempty"`
	Manager string   `json:"manager,omitempty"`
	Argv    []string `json:"argv,omitempty"`
	Close   bool     `json:"close,omitempty"`
	Copy    string   `json:"copy,omitempty"`
	Note    string   `json:"note,omitempty"`
}

// Plan is one step for each declared tool.
type Plan struct {
	Platform Platform `json:"platform"`
	Steps    []Step   `json:"steps"`
}

// SyncOptions limits Plan and Sync.
type SyncOptions struct {
	// Locked installs only from the lock, and fails for a tool with no
	// lock entry.
	Locked bool
	// Needs is a needs file. Only its tools take part.
	Needs string
	// Tools are tool names. Only these take part.
	Tools []string
	// DryRun gives the plan and changes nothing.
	DryRun bool
	// Parts limits the parts that Sync handles. Empty is all parts.
	Parts []Part
	// Harnesses limits the harnesses of the skill links.
	Harnesses []harness.ID
	// NoPlace gets the commands and the skill copies, and changes no
	// harness file: it makes and removes no skill link, no MCP entry and no
	// instruction link.
	NoPlace bool
}

// Result is the outcome of one step. Path is the file that the command of
// the tool runs.
type Result struct {
	Step Step
	Path string
	Err  error
}

// SyncReport is the outcome of Sync.
type SyncReport struct {
	Results          []Result                    `json:"results"`
	LockChanged      bool                        `json:"lock_changed"`
	Warnings         []string                    `json:"warnings,omitempty"`
	Bin              BinReport                   `json:"bin"`
	Skills           []SkillResult               `json:"skills,omitempty"`
	SkillNotes       []harness.SkillNote         `json:"skill_notes,omitempty"`
	MCP              []harness.MCPPlacement      `json:"mcp,omitempty"`
	Instructions     []harness.InstructionChange `json:"instructions,omitempty"`
	InstructionNotes []string                    `json:"instruction_notes,omitempty"`
	// refused is true when the person refused the question of the
	// repository in this sync, so the skill step asks no more.
	refused bool
}

const (
	ActionUseCopy   Action = "use_copy"
	ActionInstall   Action = "install"
	ActionSystem    Action = "system"
	ActionNeedsRoot Action = "needs_root"
	ActionNoSource  Action = "no_source"
	ActionNone      Action = "none"
)

var ErrNotLocked = errors.New("toolbed: not in the lock")

// MarshalJSON writes Err as text.
func (r Result) MarshalJSON() ([]byte, error) {
	v := struct {
		Step
		Path  string `json:"path,omitempty"`
		Error string `json:"error,omitempty"`
	}{Step: r.Step, Path: r.Path}
	if r.Err != nil {
		v.Error = r.Err.Error()
	}
	return json.Marshal(v)
}

// Plan gives one step for each declared tool, limited by Needs and Tools.
// A copy on this machine at the locked version wins; then an exact source;
// then a system manager. It asks the repository question when a tool of
// the plan has a source in the repository file that the person did not
// trust, except in a dry run, the read-only mode, and Locked.
func (b *Bed) Plan(ctx context.Context, o SyncOptions) (Plan, error) {
	return b.plan(ctx, o, true)
}

// plan is Plan. With question false, the caller asks the repository
// question itself: sync asks it before it locks.
func (b *Bed) plan(ctx context.Context, o SyncOptions, question bool) (Plan, error) {
	plan := Plan{Platform: b.platform}
	set, err := b.selected(o.Needs, o.Tools)
	if err != nil {
		return plan, err
	}
	if question && !o.Locked {
		var notes []string // the steps carry the note of a tool with no source
		if _, err := b.trustRepoSources(ctx, "plan", o.DryRun || b.dryRun, set, &notes); err != nil {
			return plan, err
		}
		// A yes changed the trust, so the layers read it again.
		if set, err = b.selected(o.Needs, o.Tools); err != nil {
			return plan, err
		}
	}
	ms, err := b.managers(ctx)
	if err != nil {
		return plan, err
	}
	for _, d := range set.Tools() {
		if !d.Spec.HasCommands(d.Name) {
			continue
		}
		e, locked := b.lock.Entry(d.Name)
		if o.Locked && !locked {
			return plan, fmt.Errorf("%w: %s; run `%s lock %s`", ErrNotLocked, d.Name, b.name, d.Name)
		}
		plan.Steps = append(plan.Steps, b.step(ctx, ms, d, e, locked))
	}
	return plan, nil
}

// Sync installs the declared tools that have no copy here, then makes the
// links and the stubs in <home>/bin. Without Locked, it first locks the
// tools that have no lock entry for this platform. It holds the install
// lock for the whole call and never runs sudo. A step error goes into its
// Result.
func (b *Bed) Sync(ctx context.Context, o SyncOptions) (SyncReport, error) {
	if !o.DryRun && !b.dryRun {
		if err := b.writable(); err != nil {
			return SyncReport{}, err
		}
		l, err := filelock.Acquire(ctx, filepath.Join(b.home.Cache(), "install.lock"))
		if err != nil {
			return SyncReport{}, err
		}
		defer func() { _ = l.Release() }() // the sync is done
	}
	return b.sync(ctx, o)
}

// sync is Sync with no install lock. The caller holds it.
func (b *Bed) sync(ctx context.Context, o SyncOptions) (SyncReport, error) {
	rep := SyncReport{Results: []Result{}}
	dry := o.DryRun || b.dryRun
	if o.has(PartCommands) {
		if err := b.syncCommands(ctx, o, &rep, dry); err != nil {
			return rep, err
		}
	}
	if o.has(PartSkills) {
		set, err := b.selected(o.Needs, o.Tools)
		if err != nil {
			return rep, err
		}
		if err := b.syncSkills(ctx, set, o, &rep); err != nil {
			return rep, err
		}
	}
	if o.has(PartMCP) {
		set, err := b.selected(o.Needs, o.Tools)
		if err != nil {
			return rep, err
		}
		if err := b.syncMCP(ctx, set, o, &rep); err != nil {
			return rep, err
		}
	}
	// The instructions belong to no tool, so a sync that names tools or a
	// needs file leaves them.
	if o.has(PartInstructions) && len(o.Tools) == 0 && o.Needs == "" {
		if err := b.syncInstructions(ctx, o, &rep); err != nil {
			return rep, err
		}
	}
	return rep, nil
}

// syncCommands runs the commands part of sync. The repository question
// comes first, so the lock step gets a trusted source.
func (b *Bed) syncCommands(ctx context.Context, o SyncOptions, rep *SyncReport, dry bool) error {
	if !o.Locked {
		if err := b.syncTrust(ctx, o, rep, dry); err != nil {
			return err
		}
	}
	if !o.Locked && !dry && !b.readOnly {
		if err := b.lockMissing(ctx, o, rep); err != nil {
			return err
		}
	}
	plan, err := b.plan(ctx, o, false)
	if err != nil {
		return err
	}
	if dry {
		for _, s := range plan.Steps {
			rep.Results = append(rep.Results, Result{Step: s, Path: s.Copy})
		}
		b.emitSync(rep.Results)
		return nil
	}
	rep.Results = b.run(ctx, plan)
	if rep.Bin, err = b.Reconcile(ctx); err != nil {
		return err
	}
	for i, r := range rep.Results {
		if r.Err == nil && r.Path == "" {
			rep.Results[i].Path = b.linkOf(r.Step.Tool)
		}
	}
	b.emitSync(rep.Results)
	return nil
}

// has tells whether the sync handles the part p. The MCP and instruction
// parts only change harness files.
func (o SyncOptions) has(p Part) bool {
	if o.NoPlace && (p == PartMCP || p == PartInstructions) {
		return false
	}
	return len(o.Parts) == 0 || slices.Contains(o.Parts, p)
}

// emitSync sends a step and a done event for each install step.
func (b *Bed) emitSync(results []Result) {
	for _, r := range results {
		b.emit(Event{Kind: EventStep, Command: "sync", Tool: r.Step.Tool, Part: PartCommands})
		errText := ""
		if r.Err != nil {
			errText = r.Err.Error()
		}
		b.emit(Event{Kind: EventDone, Command: "sync", Tool: r.Step.Tool, Part: PartCommands, Err: errText})
	}
}

// syncTrust asks the repository question for the tools of o and puts the
// note of a source that is not trusted in the report.
func (b *Bed) syncTrust(ctx context.Context, o SyncOptions, rep *SyncReport, dry bool) error {
	set, err := b.selected(o.Needs, o.Tools)
	if err != nil {
		return err
	}
	refused, err := b.trustRepoSources(ctx, "sync", dry, set, &rep.Warnings)
	rep.refused = refused
	return err
}

// lockMissing locks the tools of o that have no lock entry for this
// platform.
func (b *Bed) lockMissing(ctx context.Context, o SyncOptions, rep *SyncReport) error {
	todo, err := b.unlocked(o)
	if err != nil || len(todo) == 0 {
		return err
	}
	lr, err := b.lockTools(ctx, LockOptions{Tools: todo}, false)
	if err != nil {
		return err
	}
	rep.LockChanged = len(lr.Changes) > 0
	rep.Warnings = append(rep.Warnings, lr.Warnings...)
	return nil
}

// linkOf gives the target of the first link of a tool in <home>/bin.
func (b *Bed) linkOf(tool string) string {
	d, ok := b.Set().Lookup(tool)
	if !ok {
		return ""
	}
	bin := NewBin(b.home.Bin(), b.self)
	for _, c := range b.binCommands(d) {
		if t, ok := bin.target(c); ok {
			return t
		}
	}
	return ""
}

// run runs the install and system steps: the installs together in one mise
// call, the system steps one by one.
func (b *Bed) run(ctx context.Context, plan Plan) []Result {
	results := make([]Result, len(plan.Steps))
	ms, _ := b.managers(ctx) // Plan detected them already
	var installs []int
	var tools []mise.Tool
	for i, s := range plan.Steps {
		results[i].Step = s
		switch s.Action {
		case ActionUseCopy:
			results[i].Path = s.Copy
		case ActionInstall:
			e, _ := b.lock.Entry(s.Tool)
			installs = append(installs, i)
			tools = append(tools, b.miseTool(s.Tool, e))
		case ActionSystem:
			e, _ := b.lock.Entry(s.Tool)
			if m := b.managerOf(ms, s.Manager); m != nil {
				results[i].Err = m.Install(ctx, e.System[s.Manager], "")
			}
		}
	}
	if len(installs) == 0 {
		return results
	}
	m, err := b.mise(ctx, true)
	if err == nil {
		err = m.Install(ctx, tools)
	}
	for _, i := range installs {
		results[i].Err = err
	}
	return results
}

// step plans one tool.
func (b *Bed) step(ctx context.Context, ms []*manager.Manager, d Declared, e LockEntry, locked bool) Step {
	s := Step{Tool: d.Name, Version: e.Version, Source: b.source(d)}
	if path := b.findCopy(ctx, ms, d.Name); path != "" {
		pk, _ := b.owner(ctx, ms, path) // no owner is a copy with no manager
		if !locked || e.Version == "" || pk.Version == "" || b.accepts(d.Name, e.Version, pk.Version) {
			s.Action, s.Copy, s.Manager, s.Version = ActionUseCopy, path, pk.Manager, cmp.Or(pk.Version, e.Version)
			return s
		}
		s.Note = fmt.Sprintf("this machine has %s; the lock has %s", pk.Version, e.Version)
	}
	switch {
	case !locked || e.Version == "":
		s.Action = ActionNoSource
		s.Note = fmt.Sprintf("no version in the lock: run `%s lock %s` on a machine that has it", b.name, d.Name)
		if s.Source == "" {
			s.Note = b.noSourceNote(d.Name)
		}
	case e.Source.UserSpace() && (!e.Source.binary() || e.hasAsset(b.platform)):
		s.Action, s.Manager = ActionInstall, "mise"
	case e.Source.UserSpace() && e.emulated(b.platform):
		fb, _ := b.platform.Fallback()
		s.Action, s.Manager, s.Note = ActionInstall, "mise", fmt.Sprintf("%s runs under %s emulation", d.Name, fb)
	case e.Source.System():
		b.systemStep(ctx, ms, &s, e)
	default:
		s.Action = ActionNoSource
		s.Note = fmt.Sprintf("no source for %s: run `%s add %s --from <source>`", b.platform, b.name, d.Name)
	}
	return s
}

// noSourceNote gives the note of a tool with no source. A source that the
// repository file names and the person did not trust comes first.
func (b *Bed) noSourceNote(tool string) string {
	if b.repoSourceUntrusted(tool) {
		return fmt.Sprintf("no source: this repository names one that is not trusted. Run: %s trust", b.name)
	}
	return fmt.Sprintf("no source: run `%s add %s --from <source>`", b.name, tool)
}

// systemStep picks a system manager of this machine that the lock names.
// A manager that needs no root wins.
func (b *Bed) systemStep(ctx context.Context, ms []*manager.Manager, s *Step, e LockEntry) {
	pick := systemManager(ms, e)
	if pick == nil {
		s.Action = ActionNoSource
		s.Note = fmt.Sprintf("no system manager of this machine has %s: run `%s add %s --from <source>`", s.Tool, b.name, s.Tool)
		return
	}
	name := e.System[pick.Name()]
	pins := pick.File().PinsVersion
	version := ""
	if pins == manager.PinsTrue || pins == manager.PinsPartial {
		version = e.Version
	}
	argv, err := pick.Argv("install", name, version)
	if err != nil {
		s.Action, s.Note = ActionNoSource, err.Error()
		return
	}
	s.Manager, s.Argv = pick.Name(), argv
	if pick.File().NeedsRoot {
		// Windows has no sudo: the user runs the command in an admin
		// terminal.
		s.Action = ActionNeedsRoot
		if b.platform.OS() != "windows" {
			s.Argv = append([]string{"sudo"}, argv...)
		}
		return
	}
	s.Action = ActionSystem
	s.Close = pins != manager.PinsTrue
	if !s.Close {
		return
	}
	if found, err := pick.Search(ctx, name); err == nil && len(found) > 0 && found[0].Version != "" {
		s.Close = !b.accepts(s.Tool, e.Version, found[0].Version)
		if s.Close {
			s.Note = fmt.Sprintf("%s gives %s; the lock has %s", b.ManagerLabel(pick.Name()), found[0].Version, e.Version)
		}
	}
}

// systemManager gives the system manager of ms that the lock names. A
// manager that needs no root wins.
func systemManager(ms []*manager.Manager, e LockEntry) *manager.Manager {
	var pick *manager.Manager
	for _, m := range ms {
		if m.File().Kind != manager.KindSystem || e.System[m.Name()] == "" {
			continue
		}
		if pick == nil || (pick.File().NeedsRoot && !m.File().NeedsRoot) {
			pick = m
		}
	}
	return pick
}

// unlocked gives the tools of o that have no lock entry, or no asset for
// this platform.
func (b *Bed) unlocked(o SyncOptions) ([]string, error) {
	set, err := b.selected(o.Needs, o.Tools)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, d := range set.Tools() {
		if !d.Spec.HasCommands(d.Name) {
			continue
		}
		e, ok := b.lock.Entry(d.Name)
		if !ok || e.Version == "" || (e.Source.binary() && !e.hasAsset(b.platform) && !e.emulated(b.platform)) {
			out = append(out, d.Name)
		}
	}
	return out, nil
}

// selected gives the declared tools, limited by a needs file and names. The
// tools of the needs file count as declared.
func (b *Bed) selected(needs string, tools []string) (Set, error) {
	set := b.Set()
	if needs != "" {
		rf, err := LoadRepoFile(needs)
		if err != nil {
			return Set{}, err
		}
		l := Layer{Name: LayerNeeds, Path: needs, Tools: map[string]ToolSpec{}}
		for _, n := range rf.Needs {
			l.Tools[n] = ToolSpec{}
		}
		set = Merge(append(set.Layers(), l)...).Only(rf.Needs)
	}
	if len(tools) == 0 {
		return set, nil
	}
	for _, n := range tools {
		if _, ok := set.Lookup(n); !ok {
			return Set{}, fmt.Errorf("%w: %s is not declared; run `%s add %s`", ErrNotFound, n, b.name, n)
		}
	}
	return set.Only(tools), nil
}

// mise gives the mise program: Options.Mise, else the pinned release. With
// download false, it gives nil when the release is not in the cache.
func (b *Bed) mise(ctx context.Context, download bool) (*mise.Mise, error) {
	var m *mise.Mise
	switch {
	case b.miseProg != "":
		m = mise.New(b.miseProg, b.home.Cache())
	case download:
		var err error
		if m, err = mise.Ensure(ctx, b.home.Cache(), string(b.platform), b.http); err != nil {
			return nil, err
		}
	default:
		var ok bool
		if m, ok = mise.Cached(b.home.Cache(), string(b.platform)); !ok {
			return nil, nil
		}
	}
	env := append(os.Environ(), "PATH="+strings.Join(b.env.Path, string(os.PathListSeparator)))
	if b.env.Home != "" {
		env = append(env, "HOME="+b.env.Home)
	}
	return m.WithEnv(env, b.log), nil
}

// miseTool gives the mise form of a lock entry.
func (b *Bed) miseTool(name string, e LockEntry) mise.Tool {
	t := mise.Tool{Name: name, Backend: e.Source.Backend() + ":" + e.Source.Name(),
		Version: cmp.Or(e.Version, e.Source.Version()), Assets: map[string]mise.Asset{}}
	for p, a := range e.Assets {
		if n, err := mise.PlatformName(string(p)); err == nil {
			t.Assets[n] = mise.Asset{URL: a.URL, Checksum: "sha256:" + a.SHA256}
		}
	}
	// mise reads the asset of this platform: the emulated build goes there.
	if fb, ok := b.platform.Fallback(); ok && e.emulated(b.platform) {
		from, _ := mise.PlatformName(string(fb)) // each Platform has a mise name
		if to, err := mise.PlatformName(string(b.platform)); err == nil {
			t.Assets[to] = t.Assets[from]
		}
	}
	return t
}

// installDir gives the mise install folder of a tool, when the mise
// release is in the cache and the tool is installed.
func (b *Bed) installDir(ctx context.Context, name string, e LockEntry) string {
	if !e.Source.UserSpace() || e.Version == "" {
		return ""
	}
	m, err := b.mise(ctx, false)
	if err != nil || m == nil {
		return ""
	}
	dir, err := m.Where(ctx, b.miseTool(name, e))
	if err != nil {
		return ""
	}
	if _, err := os.Stat(dir); err != nil {
		return ""
	}
	return dir
}

func (e LockEntry) hasAsset(p Platform) bool {
	_, ok := e.Assets[p]
	return ok
}

// emulated is true when p has no asset, and the fallback platform of p
// has one.
func (e LockEntry) emulated(p Platform) bool {
	fb, ok := p.Fallback()
	return ok && !e.hasAsset(p) && e.hasAsset(fb)
}
