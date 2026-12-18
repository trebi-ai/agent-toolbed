package toolbed

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/trebi-ai/agent-toolbed/manager"
	"github.com/trebi-ai/agent-toolbed/sessionlog"
)

// Group is the group of an import candidate.
type Group string

// Target is where an import writes a candidate.
type Target string

// WarningCode names one warning of a candidate.
type WarningCode string

// Warning is one warning of a candidate.
type Warning struct {
	Code WarningCode `json:"code"`
	Text string      `json:"text"`
}

// ProjectUse is one project of a candidate and its sessions.
type ProjectUse struct {
	Project
	Sessions int `json:"sessions"`
}

// Candidate is one package that the sessions ran. Name is the package name
// of its manager and the id for a selection. Commands maps each matched
// command to its calls. Sessions counts distinct sessions; OutsideSessions
// counts the sessions with no project. UsedBy and Origins count sessions
// per log label and per origin. Declared is the layer that declares it.
// The candidate holds no command line, because a command line can hold a
// secret.
type Candidate struct {
	Name            string         `json:"name"`
	Manager         string         `json:"manager"`
	Version         string         `json:"version"`
	Commands        map[string]int `json:"commands"`
	Sessions        int            `json:"sessions"`
	Projects        []ProjectUse   `json:"projects"`
	OutsideSessions int            `json:"outside_sessions"`
	UsedBy          map[string]int `json:"used_by"`
	Origins         map[string]int `json:"origins"`
	Group           Group          `json:"group"`
	Target          Target         `json:"target"`
	Selected        bool           `json:"selected"`
	Declared        string         `json:"declared"`
	Source          string         `json:"source"`
	Exact           bool           `json:"exact"`
	Warnings        []Warning      `json:"warnings"`
}

// ScanInfo tells what a plan read.
type ScanInfo struct {
	Since  time.Time         `json:"since"`
	UsedBy []string          `json:"used_by"`
	From   []string          `json:"from"`
	Roots  []sessionlog.Root `json:"roots"`
	sessionlog.Stats
}

// ImportPlan is the result of a scan. Next is the command that imports the
// default selection; the caller fills it.
type ImportPlan struct {
	Version     int         `json:"version"`
	Scan        ScanInfo    `json:"scan"`
	MinSessions int         `json:"min_sessions"`
	MinProjects int         `json:"min_projects"`
	Candidates  []Candidate `json:"candidates"`
	Next        string      `json:"next"`
}

// ImportSpec configures a plan. UsedBy empty is each label except shell.
// From empty is each manager of this machine. MinSessions 0 is 3. Roots
// empty is sessionlog.DefaultRoots; a product appends its labelled roots.
type ImportSpec struct {
	Since       time.Time
	UsedBy      []string
	From        []string
	MinSessions int
	ProjectFile bool
	Roots       []sessionlog.Root
}

// Selection is the package names to import.
type Selection struct {
	Names []string `json:"names"`
}

// ProjectFileChange is one repository file that an import changed.
type ProjectFileChange struct {
	Path  string   `json:"path"`
	Added []string `json:"added"`
}

// Skip is a name that an import did not write where the plan said.
type Skip struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// ImportResult is what Apply wrote, or would write with a dry run.
type ImportResult struct {
	Version      int                 `json:"version"`
	Tools        []string            `json:"tools"`
	ProjectFiles []ProjectFileChange `json:"project_files"`
	Locked       []string            `json:"locked"`
	Skipped      []Skip              `json:"skipped"`
	DryRun       bool                `json:"dry_run"`
	// Plan is the plan of this import, for the CLI to print.
	Plan *ImportPlan `json:"-"`
}

// CommandOwners gives the packages of this machine that give each command
// (a name, not a path). Path of each package is its copy on PATH.
type CommandOwners interface {
	Owners(ctx context.Context, managers, commands []string) (map[string][]manager.Package, error)
}

// SourceFinder finds the exact source of a package.
type SourceFinder interface {
	FindSource(ctx context.Context, p manager.Package) (Source, error)
}

// ToolAdder adds one tool, as toolbed add does.
type ToolAdder interface {
	Add(ctx context.Context, name string, o AddOptions) (Change, error)
}

// DeclaredTools tells which tools the layers declare and lock.
type DeclaredTools interface {
	Lookup(name string) (Declared, bool)
	Locked(name string) (LockEntry, bool)
}

// ImporterDeps are the parts of an Importer. A *Bed is each of Owners,
// Sources, Adder and Declared. UserHome and LogEnv give the default roots.
// SourceTimeout 0 is 5 s.
type ImporterDeps struct {
	Owners        CommandOwners
	Sources       SourceFinder
	Adder         ToolAdder
	Declared      DeclaredTools
	Projects      *ProjectResolver
	UserHome      string
	LogEnv        sessionlog.Env
	SourceTimeout time.Duration
	Logger        *slog.Logger
}

// Importer finds the tools that agent sessions ran and adds them. It never
// installs a tool.
type Importer struct {
	owners        CommandOwners
	sources       SourceFinder
	adder         ToolAdder
	declared      DeclaredTools
	projects      *ProjectResolver
	home          string
	logEnv        sessionlog.Env
	sourceTimeout time.Duration
	noise         map[string]bool
	base          []string
	log           *slog.Logger
}

// scan holds the uses that a read found, before the owners are known.
type scan struct {
	calls    []scanCall
	uses     []scanUse
	projects []Project
	index    map[Project]int
	names    map[string]bool
}

type scanCall struct{ label, session, origin string }

type scanUse struct {
	name, path string
	project    int
	call       int
}

// tally counts the uses of one package.
type tally struct {
	pkg      manager.Package
	commands map[string]int
	sessions map[string]bool
	projects map[int]map[string]bool
	outside  map[string]bool
	usedBy   map[string]map[string]bool
	origins  map[string]map[string]bool
}

const (
	GroupYours    Group = "yours"
	GroupProject  Group = "project"
	GroupBase     Group = "base"
	GroupAdHoc    Group = "ad-hoc"
	GroupNoise    Group = "noise"
	GroupDeclared Group = "declared"
)

const (
	TargetTools       Target = "tools"
	TargetProjectFile Target = "project_file"
	TargetNone        Target = "none"
)

const (
	WarnNoSource      WarningCode = "no_source"
	WarnCloseVersion  WarningCode = "close_version"
	WarnCommonWord    WarningCode = "common_word"
	WarnManyOwners    WarningCode = "many_owners"
	WarnLockDiffers   WarningCode = "lock_differs"
	WarnNotRepository WarningCode = "not_repository"
	WarnRootGone      WarningCode = "root_gone"
	WarnNoTime        WarningCode = "no_time"
)

// The defaults of a plan.
const (
	importPlanVersion  = 1
	defaultMinSessions = 3
	defaultMinProjects = 3
	sourceWorkers      = 8
)

var (
	ErrUnknownLabel   = errors.New("toolbed: unknown log label")
	ErrUnknownManager = errors.New("toolbed: unknown manager")
	ErrUnknownName    = errors.New("toolbed: no such candidate")
	ErrAmbiguous      = errors.New("toolbed: the command has two owners")
	// ErrCanceled means that the user left the picker.
	ErrCanceled = errors.New("toolbed: canceled: nothing written")

	// commandWord is a word that can be a command name.
	commandWord = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.+@-]*$`)
)

func NewImporter(deps ImporterDeps) *Importer {
	im := &Importer{owners: deps.Owners, sources: deps.Sources, adder: deps.Adder, declared: deps.Declared,
		projects: deps.Projects, home: deps.UserHome, logEnv: deps.LogEnv, sourceTimeout: cmp.Or(deps.SourceTimeout, 5*time.Second),
		noise: map[string]bool{}, base: wordList(importBase), log: cmp.Or(deps.Logger, slog.Default())}
	for _, w := range wordList(importNoise) {
		im.noise[w] = true
	}
	if im.projects == nil {
		im.projects = NewProjectResolver(deps.UserHome, nil)
	}
	return im
}

// ImportPlan builds the Importer from the bed and plans an import.
func (b *Bed) ImportPlan(ctx context.Context, spec ImportSpec) (*ImportPlan, error) {
	plan, err := b.newImporter(b.defaultTempDirs()).Plan(ctx, spec)
	if err != nil {
		return nil, err
	}
	b.emit(Event{Kind: EventProgress, Command: "import", Done: int64(plan.Scan.Files), Total: int64(plan.Scan.Files)})
	return plan, nil
}

// ImportOptions configures Import. Select names tools to import, else
// Choose runs.
type ImportOptions struct {
	Spec     ImportSpec
	Select   []string
	DryRun   bool
	TempDirs []string
}

// Import plans the import, asks for the selection, and applies it.
func (b *Bed) Import(ctx context.Context, o ImportOptions) (*ImportResult, error) {
	dirs := b.defaultTempDirs()
	if o.TempDirs != nil {
		dirs = o.TempDirs
	}
	plan, err := b.newImporter(dirs).Plan(ctx, o.Spec)
	if err != nil {
		return nil, err
	}
	b.emit(Event{Kind: EventProgress, Command: "import", Done: int64(plan.Scan.Files), Total: int64(plan.Scan.Files)})
	dry := o.DryRun || b.dryRun
	res := newImportResult(plan, dry)
	sel, err := b.importSelection(ctx, plan, o.Select)
	if err != nil {
		return res, err
	}
	if !dry {
		if err := b.writable(); err != nil {
			return res, err
		}
	}
	out, err := b.newImporter(dirs).Apply(ctx, plan, sel, dry)
	if out != nil {
		out.Plan = plan
		return out, err
	}
	return res, err
}

// importSelection asks for the tools of an import. With names, it confirms
// them; else it chooses from the groups and confirms the base tools.
func (b *Bed) importSelection(ctx context.Context, plan *ImportPlan, names []string) (Selection, error) {
	if len(names) > 0 {
		sel, err := plan.Select(names)
		if err != nil {
			return Selection{}, err
		}
		ok, err := b.confirm(ctx, Question{Kind: AskImport, Text: fmt.Sprintf("Import %s?", strings.Join(sel.Names, ", "))})
		if err != nil {
			return Selection{}, err
		}
		if !ok {
			return Selection{}, ErrCanceled
		}
		return sel, nil
	}
	q := importQuestion(plan)
	keys, err := b.choose(ctx, q, importOptions(plan))
	if err != nil {
		return Selection{}, err
	}
	sel := Selection{Names: keys}
	base := planGroupNames(plan, GroupBase)
	if len(base) == 0 {
		return sel, nil
	}
	ok, err := b.confirm(ctx, Question{Kind: AskImportBase, Text: fmt.Sprintf("Add the base tools %s?", strings.Join(base, ", "))})
	if err != nil || !ok {
		return sel, err
	}
	sel.Names = append(sel.Names, base...)
	return sel, nil
}

// importQuestion gives the question of the import picker.
func importQuestion(plan *ImportPlan) Question {
	q := Question{Kind: AskImport, Multi: true, Text: "Space to select, Enter to import"}
	for _, g := range []Group{GroupDeclared, GroupNoise} {
		if ns := planGroupNames(plan, g); len(ns) > 0 {
			q.Detail = append(q.Detail, fmt.Sprintf("%s: %s", g, strings.Join(ns, ", ")))
		}
	}
	return q
}

// importOptions gives the choices of the import picker.
func importOptions(plan *ImportPlan) []Option {
	var opts []Option
	for _, g := range []Group{GroupYours, GroupProject, GroupAdHoc} {
		for _, c := range plan.Candidates {
			if c.Group == g {
				opts = append(opts, Option{Key: c.Name, Label: candidateLabel(c), Selected: c.Selected})
			}
		}
	}
	return opts
}

// newImporter builds the Importer of the bed.
func (b *Bed) newImporter(tempDirs []string) *Importer {
	return NewImporter(ImporterDeps{Owners: b, Sources: b, Adder: b, Declared: b,
		Projects: NewProjectResolver(b.env.Home, tempDirs), UserHome: b.env.Home,
		LogEnv: sessionlog.Env{ClaudeConfigDir: b.getenvValue("CLAUDE_CONFIG_DIR"),
			CodexHome: b.getenvValue("CODEX_HOME"), HistFile: b.getenvValue("HISTFILE"),
			XDGDataHome: b.getenvValue("XDG_DATA_HOME")},
		Logger: b.log})
}

// defaultTempDirs are the folders whose work has no project.
func (b *Bed) defaultTempDirs() []string {
	dirs := []string{b.getenvValue("TMPDIR"), b.getenvValue("TEMP"), "/tmp", "/private/tmp"}
	if b.platform.OS() == "darwin" {
		dirs = append(dirs, "/var/folders", "/private/var/folders")
	}
	return dirs
}

// newImportResult gives an empty import result with the plan.
func newImportResult(plan *ImportPlan, dry bool) *ImportResult {
	return &ImportResult{Version: importPlanVersion, Tools: []string{}, ProjectFiles: []ProjectFileChange{},
		Locked: []string{}, Skipped: []Skip{}, DryRun: dry, Plan: plan}
}

// planGroupNames gives the candidate names of a group.
func planGroupNames(plan *ImportPlan, g Group) []string {
	var names []string
	for _, c := range plan.Candidates {
		if c.Group == g {
			names = append(names, c.Name)
		}
	}
	return names
}

// candidateLabel is the label of one candidate in the picker.
func candidateLabel(c Candidate) string {
	var projects []string
	for _, p := range c.Projects {
		projects = append(projects, fmt.Sprintf("%s %d", p.Name, p.Sessions))
	}
	if len(projects) > 3 {
		projects = append(projects[:3], fmt.Sprintf("+%d", len(projects)-3))
	}
	proj := strings.Join(projects, ", ")
	if c.OutsideSessions > 0 {
		proj = strings.TrimPrefix(proj+fmt.Sprintf(", %d outside", c.OutsideSessions), ", ")
	}
	src := cmp.Or(c.Source, "no source")
	var warns []string
	for _, w := range c.Warnings {
		warns = append(warns, string(w.Code))
	}
	cells := []string{c.Name, c.Version, plural(c.Sessions, "session"), proj, src, strings.Join(warns, ",")}
	cells = slices.DeleteFunc(cells, func(s string) bool { return s == "" })
	return fmt.Sprintf("%-8s %s", c.Group, strings.Join(cells, "  "))
}

// plural gives "1 session" or "2 sessions".
func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}

// Plan reads the session logs, maps each command to its package, counts
// sessions per project, and sorts the packages into groups. It looks up
// the source of each candidate that is not noise or declared, with a
// timeout for each. It writes nothing.
func (im *Importer) Plan(ctx context.Context, spec ImportSpec) (*ImportPlan, error) {
	spec.MinSessions = cmp.Or(spec.MinSessions, defaultMinSessions)
	roots, labels, err := im.roots(spec)
	if err != nil {
		return nil, err
	}
	sc := &scan{index: map[Project]int{}, names: map[string]bool{}}
	st, err := sessionlog.NewReader(roots, sessionlog.ReaderOptions{Since: spec.Since, Logger: im.log}).Read(ctx, sc.add(im.projects))
	if err != nil {
		return nil, err
	}
	owners, err := im.owners.Owners(ctx, spec.From, slices.Sorted(maps.Keys(sc.names)))
	if err != nil {
		return nil, err
	}
	plan := &ImportPlan{Version: importPlanVersion, MinSessions: spec.MinSessions, MinProjects: defaultMinProjects,
		Scan: ScanInfo{Since: spec.Since, UsedBy: labels, From: slices.Clone(spec.From), Roots: roots, Stats: st}}
	for _, t := range sc.tally(owners) {
		plan.Candidates = append(plan.Candidates, im.candidate(t, sc, owners, spec))
	}
	if len(plan.Scan.From) == 0 {
		plan.Scan.From = []string{}
		for _, c := range plan.Candidates {
			if !slices.Contains(plan.Scan.From, c.Manager) {
				plan.Scan.From = append(plan.Scan.From, c.Manager)
			}
		}
		slices.Sort(plan.Scan.From)
	}
	im.findSources(ctx, plan.Candidates)
	slices.SortFunc(plan.Candidates, compareCandidates)
	if plan.Candidates == nil {
		plan.Candidates = []Candidate{}
	}
	return plan, nil
}

// Apply adds each selected name with no install. A tools target goes to
// the user config. A project_file target goes to the repository file of
// each strong repository; a folder project or a root that does not exist
// gets a Skip, and the name goes to the user config. dryRun writes nothing
// and gives the same result. On an adder error, the names before it stay
// written.
func (im *Importer) Apply(ctx context.Context, plan *ImportPlan, sel Selection, dryRun bool) (*ImportResult, error) {
	res := &ImportResult{Version: importPlanVersion, Tools: []string{}, ProjectFiles: []ProjectFileChange{}, Locked: []string{},
		Skipped: []Skip{}, DryRun: dryRun}
	for _, n := range sel.Names {
		c := plan.candidate(n)
		if c == nil {
			return res, fmt.Errorf("import %s: %w", n, ErrUnknownName)
		}
		if c.Group == GroupDeclared {
			res.Skipped = append(res.Skipped, Skip{Name: n, Reason: "already declared in the " + c.Declared + " layer"})
			continue
		}
		toTools := c.Target != TargetProjectFile
		if !toTools {
			var err error
			if toTools, err = im.applyProjects(ctx, plan, c, dryRun, res); err != nil {
				return res, err
			}
		}
		if toTools {
			ch, err := im.adder.Add(ctx, n, AddOptions{NoInstall: true, DryRun: dryRun})
			if err != nil {
				return res, fmt.Errorf("import %s: %w", n, err)
			}
			res.Tools = append(res.Tools, n)
			res.addLocked(n, ch)
		}
	}
	return res, nil
}

// roots gives the roots of the labels of spec, and the labels.
func (im *Importer) roots(spec ImportSpec) ([]sessionlog.Root, []string, error) {
	all := spec.Roots
	if len(all) == 0 {
		all = sessionlog.DefaultRoots(im.home, im.logEnv)
	}
	var known []string
	for _, r := range all {
		if !slices.Contains(known, r.Label) {
			known = append(known, r.Label)
		}
	}
	labels := slices.Clone(spec.UsedBy)
	if len(labels) == 0 {
		labels = slices.DeleteFunc(slices.Clone(known), func(l string) bool { return l == sessionlog.LabelShell })
	}
	known = append(known, sessionlog.LabelOMP, sessionlog.LabelOpenCode, sessionlog.LabelShell)
	for _, l := range labels {
		if !slices.Contains(known, l) {
			slices.Sort(known)
			return nil, nil, fmt.Errorf("%w: %s; known: %s", ErrUnknownLabel, l, strings.Join(slices.Compact(known), ", "))
		}
	}
	var roots []sessionlog.Root
	for _, r := range all {
		if slices.Contains(labels, r.Label) {
			roots = append(roots, r)
		}
	}
	if len(roots) == 0 {
		return nil, nil, sessionlog.ErrNoRoots
	}
	slices.Sort(labels)
	return roots, labels, nil
}

// candidate makes the candidate of one tally and sorts it into a group.
func (im *Importer) candidate(t *tally, sc *scan, owners map[string][]manager.Package, spec ImportSpec) Candidate {
	c := Candidate{Name: t.pkg.Name, Manager: t.pkg.Manager, Version: t.pkg.Version, Commands: t.commands,
		Sessions: len(t.sessions), OutsideSessions: len(t.outside), UsedBy: counts(t.usedBy), Origins: counts(t.origins),
		Projects: []ProjectUse{}, Warnings: []Warning{}, Target: TargetTools}
	for i, s := range t.projects {
		c.Projects = append(c.Projects, ProjectUse{Project: sc.projects[i], Sessions: len(s)})
	}
	slices.SortFunc(c.Projects, func(a, b ProjectUse) int { return cmp.Or(b.Sessions-a.Sessions, strings.Compare(a.Root, b.Root)) })
	im.group(&c, spec)
	cmds := slices.Sorted(maps.Keys(c.Commands))
	for _, cmd := range cmds {
		if len(owners[cmd]) > 1 {
			var names []string
			for _, o := range owners[cmd] {
				names = append(names, o.Manager+" "+o.Name)
			}
			c.warn(WarnManyOwners, fmt.Sprintf("%s comes from %s", cmd, strings.Join(names, " and ")))
		}
		if im.noise[cmd] && c.Group != GroupNoise {
			c.warn(WarnCommonWord, fmt.Sprintf("%s is a common word; its calls can be text, not this tool", cmd))
		}
	}
	if e, ok := im.declared.Locked(c.Name); ok && e.Version != "" && c.Version != "" && e.Version != c.Version {
		c.warn(WarnLockDiffers, fmt.Sprintf("the lock has %s, this machine has %s", e.Version, c.Version))
	}
	if spec.ProjectFile && c.Group == GroupProject {
		for _, p := range c.strong(spec.MinSessions) {
			if p.Kind == ProjectFolder {
				c.warn(WarnNotRepository, fmt.Sprintf("%s is not a repository; the tool goes to tools:", p.Root))
			}
		}
	}
	return c
}

// group sorts a candidate into its group.
func (im *Importer) group(c *Candidate, spec ImportSpec) {
	strong := len(c.strong(spec.MinSessions))
	switch {
	case !slices.ContainsFunc(slices.Collect(maps.Keys(c.Commands)), func(n string) bool { return !im.noise[n] }):
		c.Group = GroupNoise
	case im.isDeclared(c):
		c.Group, c.Target = GroupDeclared, TargetNone
	case slices.ContainsFunc(im.base, func(p string) bool { ok, _ := path.Match(p, c.Name); return ok }):
		c.Group = GroupBase
	case c.Sessions < spec.MinSessions:
		c.Group = GroupAdHoc
	case strong >= defaultMinProjects:
		c.Group, c.Selected = GroupYours, true
	case strong > 0:
		c.Group, c.Selected = GroupProject, true
		if spec.ProjectFile {
			c.Target = TargetProjectFile
		}
	default:
		c.Group = GroupAdHoc
	}
}

// isDeclared finds the layer that declares the package or one of its
// commands.
func (im *Importer) isDeclared(c *Candidate) bool {
	for _, n := range append([]string{c.Name}, slices.Sorted(maps.Keys(c.Commands))...) {
		if d, ok := im.declared.Lookup(n); ok {
			c.Declared = string(d.Layer)
			return true
		}
	}
	return false
}

// findSources looks up the sources in parallel. A lookup that fails or
// times out gives a no_source warning.
func (im *Importer) findSources(ctx context.Context, cands []Candidate) {
	sem := make(chan struct{}, sourceWorkers)
	var wg sync.WaitGroup
	for i := range cands {
		c := &cands[i]
		if c.Group == GroupNoise || c.Group == GroupDeclared {
			continue
		}
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			src, err := im.findSource(ctx, manager.Package{Manager: c.Manager, Name: c.Name, Version: c.Version})
			switch {
			case err != nil:
				c.warn(WarnNoSource, "no source for other machines: "+err.Error())
			case src.System():
				c.Source = string(src)
				c.warn(WarnCloseVersion, "only the manager of another machine gives it, maybe at a close version")
			default:
				c.Source, c.Exact = string(src), true
			}
		})
	}
	wg.Wait()
}

// findSource runs one lookup with the timeout. A finder that does not stop
// at the deadline is left behind.
func (im *Importer) findSource(ctx context.Context, p manager.Package) (Source, error) {
	ctx, cancel := context.WithTimeout(ctx, im.sourceTimeout)
	defer cancel()
	type found struct {
		src Source
		err error
	}
	ch := make(chan found, 1)
	go func() {
		src, err := im.sources.FindSource(ctx, p)
		ch <- found{src, err}
	}()
	select {
	case f := <-ch:
		return f.src, f.err
	case <-ctx.Done():
		return "", fmt.Errorf("source lookup: %w", ctx.Err())
	}
}

// applyProjects adds a project tool to the repository file of each strong
// repository. It gives true when the name must also go to the user config.
func (im *Importer) applyProjects(ctx context.Context, plan *ImportPlan, c *Candidate, dryRun bool, res *ImportResult) (bool, error) {
	toTools := false
	for _, p := range c.strong(plan.MinSessions) {
		if p.Kind != ProjectRepo {
			res.Skipped = append(res.Skipped, Skip{Name: c.Name, Reason: fmt.Sprintf("%s: %s is not a repository; added to tools:", WarnNotRepository, p.Root)})
			toTools = true
			continue
		}
		if _, err := os.Stat(p.Root); err != nil {
			res.Skipped = append(res.Skipped, Skip{Name: c.Name, Reason: fmt.Sprintf("%s: %s does not exist; added to tools:", WarnRootGone, p.Root)})
			toTools = true
			continue
		}
		ch, err := im.adder.Add(ctx, c.Name, AddOptions{NoInstall: true, ProjectFile: true, RepoRoot: p.Root, DryRun: dryRun})
		if err != nil {
			return false, fmt.Errorf("import %s: %w", c.Name, err)
		}
		res.addProjectFile(cmp.Or(ch.File, filepath.Join(p.Root, RepoFileName)), c.Name)
		res.addLocked(c.Name, ch)
	}
	return toTools, nil
}

// Select maps names to package names. A package name wins; a command name
// maps to its owner.
func (p *ImportPlan) Select(names []string) (Selection, error) {
	var sel Selection
	for _, n := range names {
		n = strings.TrimSpace(n)
		if n == "" {
			continue
		}
		pkg := ""
		if p.candidate(n) != nil {
			pkg = n
		} else {
			var owners []string
			for _, c := range p.Candidates {
				if _, ok := c.Commands[n]; ok && !slices.Contains(owners, c.Name) {
					owners = append(owners, c.Name)
				}
			}
			switch len(owners) {
			case 0:
				return Selection{}, fmt.Errorf("%w: %s; close names: %s", ErrUnknownName, n, strings.Join(p.closest(n, 3), ", "))
			case 1:
				pkg = owners[0]
			default:
				return Selection{}, fmt.Errorf("%w: %s comes from %s; select one of them", ErrAmbiguous, n, strings.Join(owners, " and "))
			}
		}
		if !slices.Contains(sel.Names, pkg) {
			sel.Names = append(sel.Names, pkg)
		}
	}
	return sel, nil
}

// Defaults gives the selected candidates: yours and project.
func (p *ImportPlan) Defaults() Selection {
	sel := Selection{Names: []string{}}
	for _, c := range p.Candidates {
		if c.Selected && !slices.Contains(sel.Names, c.Name) {
			sel.Names = append(sel.Names, c.Name)
		}
	}
	return sel
}

// candidate gives the first candidate with the package name.
func (p *ImportPlan) candidate(name string) *Candidate {
	for i := range p.Candidates {
		if p.Candidates[i].Name == name {
			return &p.Candidates[i]
		}
	}
	return nil
}

// closest gives the n candidate and command names nearest to name.
func (p *ImportPlan) closest(name string, n int) []string {
	var all []string
	for _, c := range p.Candidates {
		all = append(all, c.Name)
		all = append(all, slices.Collect(maps.Keys(c.Commands))...)
	}
	slices.Sort(all)
	all = slices.Compact(all)
	slices.SortStableFunc(all, func(a, b string) int { return distance(name, a) - distance(name, b) })
	return all[:min(n, len(all))]
}

// add gives the func that records each call of a read.
func (sc *scan) add(projects *ProjectResolver) func(sessionlog.Call) {
	return func(c sessionlog.Call) {
		ci := len(sc.calls)
		sc.calls = append(sc.calls, scanCall{label: c.Label, session: c.Label + "\x00" + c.Session, origin: c.Origin})
		for _, u := range c.Script.Uses(c.Dir) {
			if !commandWord.MatchString(u.Name) {
				continue
			}
			p := projects.Resolve(u.Dir)
			pi, ok := sc.index[p]
			if !ok {
				pi = len(sc.projects)
				sc.projects = append(sc.projects, p)
				sc.index[p] = pi
			}
			sc.uses = append(sc.uses, scanUse{name: u.Name, path: u.Path, project: pi, call: ci})
			sc.names[u.Name] = true
		}
	}
}

// tally counts the uses per package. A use with a path counts only when
// its folder is the folder of the copy of the package.
func (sc *scan) tally(owners map[string][]manager.Package) []*tally {
	byKey := map[string]*tally{}
	var order []string
	for _, u := range sc.uses {
		for _, pk := range owners[u.name] {
			if u.path != "" && !sameFolder(u.path, pk.Path) {
				continue
			}
			key := pk.Manager + "\x00" + pk.Name
			t := byKey[key]
			if t == nil {
				t = &tally{pkg: pk, commands: map[string]int{}, sessions: map[string]bool{}, projects: map[int]map[string]bool{},
					outside: map[string]bool{}, usedBy: map[string]map[string]bool{}, origins: map[string]map[string]bool{}}
				byKey[key] = t
				order = append(order, key)
			}
			c := sc.calls[u.call]
			t.commands[u.name]++
			t.sessions[c.session] = true
			if sc.projects[u.project].Kind == ProjectNone {
				t.outside[c.session] = true
			} else {
				addSet(t.projects, u.project, c.session)
			}
			addSet(t.usedBy, c.label, c.session)
			if c.origin != "" {
				addSet(t.origins, c.origin, c.session)
			}
		}
	}
	out := make([]*tally, 0, len(order))
	for _, k := range order {
		out = append(out, byKey[k])
	}
	return out
}

// strong gives the projects of a repository or a folder with at least
// minSessions sessions.
func (c *Candidate) strong(minSessions int) []ProjectUse {
	var out []ProjectUse
	for _, p := range c.Projects {
		if p.Kind != ProjectNone && p.Sessions >= minSessions {
			out = append(out, p)
		}
	}
	return out
}

func (c *Candidate) warn(code WarningCode, text string) {
	c.Warnings = append(c.Warnings, Warning{Code: code, Text: text})
}

func (r *ImportResult) addLocked(name string, ch Change) {
	if len(ch.Lock) > 0 && !slices.Contains(r.Locked, name) {
		r.Locked = append(r.Locked, name)
	}
}

func (r *ImportResult) addProjectFile(path, name string) {
	for i := range r.ProjectFiles {
		if r.ProjectFiles[i].Path == path {
			r.ProjectFiles[i].Added = append(r.ProjectFiles[i].Added, name)
			return
		}
	}
	r.ProjectFiles = append(r.ProjectFiles, ProjectFileChange{Path: path, Added: []string{name}})
}

// Owners gives, for each command, the packages of this machine that give
// a copy of it on PATH, through the managers named (all when empty). Path
// of each package is the copy. A command with no owned copy is not in the
// map.
func (b *Bed) Owners(ctx context.Context, managers, commands []string) (map[string][]manager.Package, error) {
	var known []string
	for _, f := range b.reg.Files() {
		known = append(known, f.Name)
	}
	for _, m := range managers {
		if !slices.Contains(known, m) {
			return nil, fmt.Errorf("%w: %s; known: %s", ErrUnknownManager, m, strings.Join(known, ", "))
		}
	}
	ms, err := b.managers(ctx)
	if err != nil {
		return nil, err
	}
	if len(managers) > 0 {
		ms = slices.DeleteFunc(slices.Clone(ms), func(m *manager.Manager) bool { return !slices.Contains(managers, m.Name()) })
	}
	out := map[string][]manager.Package{}
	var mu sync.Mutex
	next := make(chan string)
	var wg sync.WaitGroup
	for range sourceWorkers {
		wg.Go(func() {
			for c := range next {
				pkgs := b.copyOwners(ctx, ms, c)
				if len(pkgs) > 0 {
					mu.Lock()
					out[c] = pkgs
					mu.Unlock()
				}
			}
		})
	}
	for _, c := range commands {
		next <- c
	}
	close(next)
	wg.Wait()
	return out, ctx.Err()
}

// Lookup gives the layer that declares a tool, as Set().Lookup.
func (b *Bed) Lookup(name string) (Declared, bool) { return b.Set().Lookup(name) }

// Locked gives the lock entry of a tool.
func (b *Bed) Locked(name string) (LockEntry, bool) { return b.lock.Entry(name) }

// copyOwners gives the owner of each copy of a command on PATH. An owner
// must list the package, and must give the command when its bins are
// known: a shim that links to its manager (a mise shim, a rustup proxy) is
// no copy of that manager.
func (b *Bed) copyOwners(ctx context.Context, ms []*manager.Manager, command string) []manager.Package {
	var out []manager.Package
	for _, p := range b.env.FindAll(command, b.home.Bin()) {
		pk, ok, err := manager.OwnerOf(ctx, ms, p)
		if err != nil || !ok || pk.Name == "" || !b.gives(ctx, ms, pk, command) {
			continue
		}
		pk.Path = p
		if !slices.ContainsFunc(out, func(o manager.Package) bool { return o.Manager == pk.Manager && o.Name == pk.Name }) {
			out = append(out, pk)
		}
	}
	return out
}

// gives is true when the manager of pk lists it and its bins hold command.
func (b *Bed) gives(ctx context.Context, ms []*manager.Manager, pk manager.Package, command string) bool {
	m := b.managerOf(ms, pk.Manager)
	if m == nil {
		return false
	}
	listed, err := m.List(ctx)
	if err == nil && len(listed) > 0 && !slices.ContainsFunc(listed, func(l manager.Package) bool { return l.Name == pk.Name }) {
		return false
	}
	bins, err := m.Bins(ctx, pk)
	return err != nil || len(bins) == 0 || slices.Contains(bins, command) || slices.Contains(bins, command+".exe")
}

// compareCandidates sorts by group, then by sessions (most first), then by
// name.
func compareCandidates(a, b Candidate) int {
	order := []Group{GroupYours, GroupProject, GroupBase, GroupAdHoc, GroupDeclared, GroupNoise}
	return cmp.Or(slices.Index(order, a.Group)-slices.Index(order, b.Group), b.Sessions-a.Sessions,
		strings.Compare(a.Name, b.Name), strings.Compare(a.Manager, b.Manager))
}

// sameFolder is true when the folder of typed is the folder of the copy,
// or of the real file of the copy.
func sameFolder(typed, copyPath string) bool {
	if copyPath == "" || !filepath.IsAbs(typed) {
		return false
	}
	dir := filepath.Dir(filepath.Clean(typed))
	if dir == filepath.Dir(copyPath) {
		return true
	}
	real, err := filepath.EvalSymlinks(copyPath)
	return err == nil && dir == filepath.Dir(real)
}

func addSet[K comparable](m map[K]map[string]bool, k K, v string) {
	if m[k] == nil {
		m[k] = map[string]bool{}
	}
	m[k][v] = true
}

func counts(m map[string]map[string]bool) map[string]int {
	out := make(map[string]int, len(m))
	for k, s := range m {
		out[k] = len(s)
	}
	return out
}

// distance is the edit distance of two names.
func distance(a, b string) int {
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(b)]
}
