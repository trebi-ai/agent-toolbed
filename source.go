package toolbed

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/trebi-ai/agent-toolbed/internal/filelock"
	"github.com/trebi-ai/agent-toolbed/internal/mise"
	"github.com/trebi-ai/agent-toolbed/manager"
)

// LockOptions limits LockTools.
type LockOptions struct {
	// Platforms are the platforms to lock. Empty is the platforms in the
	// lock entry, else all.
	Platforms []Platform
	// Tools are the tools to lock. Empty is each declared tool.
	Tools []string
	// DryRun saves nothing.
	DryRun bool
}

// LockReport is what LockTools changed, or would change with DryRun.
type LockReport struct {
	Changes  []LockChange `json:"changes"`
	Warnings []string     `json:"warnings,omitempty"`
}

// lockCandidate is one tool for LockTools: the entry to fill and the copy
// of this machine.
type lockCandidate struct {
	name  string
	from  Source
	entry LockEntry
	had   bool
	copy  manager.Package
}

// miseDownloadTimeout bounds the download of the pinned mise.
const miseDownloadTimeout = 5 * time.Minute

// githubURL finds owner/repo in a GitHub URL.
var githubURL = regexp.MustCompile(`^https?://github\.com/([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+?)(?:\.git)?(?:/|$)`)

// lockEntryEmpty is true when a candidate gives nothing to store.
func lockEntryEmpty(e LockEntry) bool {
	return e.Version == "" && len(e.Skills) == 0 && e.MCP == nil
}

func lockEntryUnchanged(c *lockCandidate, old LockEntry) bool {
	return c.had && reflect.DeepEqual(old, c.entry)
}

// remoteMCPOnly is a remote MCP server with no command, version, or source
// to lock.
func remoteMCPOnly(e *LockEntry) bool {
	return e.MCP != nil && len(e.MCP.Command) == 0 && e.Version == "" && e.Source == ""
}

// LockTools finds a source for each tool and fills its lock entry: the
// version of the copy of this machine (or of the lock), the source, and the
// asset of each platform. Source order: from: of the layer that wins, then
// FindSource for the copy. It asks the repository question when a tool of
// o has a source in the repository file that the person did not trust,
// except in a dry run.
func (b *Bed) LockTools(ctx context.Context, o LockOptions) (LockReport, error) {
	return b.lockTools(ctx, o, true)
}

// lockTools is LockTools. With question false, the caller asks the
// repository question itself: sync asks it before it locks.
func (b *Bed) lockTools(ctx context.Context, o LockOptions, question bool) (LockReport, error) {
	var rep LockReport
	dry := o.DryRun || b.dryRun
	if question {
		if err := b.lockTrust(ctx, o, dry, &rep); err != nil {
			return rep, err
		}
	}
	if !dry {
		unlock, err := b.beginWrite(ctx)
		if err != nil {
			return rep, err
		}
		defer unlock()
	}
	set := b.Set()
	names := o.Tools
	if len(names) == 0 {
		for _, d := range set.Tools() {
			names = append(names, d.Name)
		}
	}
	ms, err := b.managers(ctx)
	if err != nil {
		return rep, err
	}
	for _, n := range names {
		b.emit(Event{Kind: EventStep, Command: "lock", Tool: n, Part: PartCommands})
		d, ok := set.Lookup(n)
		if !ok {
			err := fmt.Errorf("%w: %s is not declared; run `%s add %s`", ErrNotFound, n, b.name, n)
			b.emit(Event{Kind: EventDone, Command: "lock", Tool: n, Part: PartCommands, Err: err.Error()})
			return rep, err
		}
		c := b.candidate(ctx, ms, d)
		warns := b.lockOne(ctx, &c, o.Platforms)
		rep.Warnings = append(rep.Warnings, warns...)
		old, _ := b.lock.Entry(n)
		if lockEntryEmpty(c.entry) || lockEntryUnchanged(&c, old) {
			b.emit(Event{Kind: EventDone, Command: "lock", Tool: n, Part: PartCommands})
			continue
		}
		b.lock.Set(n, c.entry)
		rep.Changes = append(rep.Changes, LockChange{Tool: n, From: old.Version, To: c.entry.Version,
			Manager: c.copy.Manager, Source: c.entry.Source, Platforms: len(c.entry.Assets)})
		b.emit(Event{Kind: EventDone, Command: "lock", Tool: n, Part: PartCommands})
	}
	if dry || len(rep.Changes) == 0 {
		return rep, nil
	}
	return rep, b.lock.Save()
}

// beginWrite takes the write lock and reads the files again under it. The
// caller calls the func to release it.
func (b *Bed) beginWrite(ctx context.Context) (func(), error) {
	if err := b.writable(); err != nil {
		return nil, err
	}
	l, err := filelock.Acquire(ctx, filepath.Join(b.home.Cache(), "write.lock"))
	if err != nil {
		return nil, err
	}
	if err := b.reload(); err != nil {
		_ = l.Release() // the reload error wins
		return nil, err
	}
	return func() {
		_ = l.Release() // nothing to report after the change
	}, nil
}

// FindSource finds an exact source for a package of this machine: the
// source template of its manager; for a system manager, a GitHub URL of the
// package, then the mise registry (the first candidate that mise can lock
// at the version wins); else system for a system manager. It writes no lock
// entry.
func (b *Bed) FindSource(ctx context.Context, p manager.Package) (Source, error) {
	ms, err := b.managers(ctx)
	if err != nil {
		return "", err
	}
	m := b.managerOf(ms, p.Manager)
	if m == nil {
		return "", fmt.Errorf("%w: no source for %s: no manager of this machine owns it", ErrNotFound, p.Name)
	}
	if s, ok := m.Source(p); ok {
		if src, err := ParseSource(s); err == nil {
			return src, nil
		}
	}
	if m.File().Kind != manager.KindSystem {
		return "", fmt.Errorf("%w: no source for %s (%s)", ErrNotFound, p.Name, p.Manager)
	}
	if p.Version != "" {
		if src, ok := b.exactSource(ctx, m, p); ok {
			return src, nil
		}
	}
	return sourceSystem, nil
}

// exactSource tries the GitHub URLs of a package, then the registry.
func (b *Bed) exactSource(ctx context.Context, m *manager.Manager, p manager.Package) (Source, bool) {
	cands := githubSources(ctx, m, p.Name)
	mi, err := b.sourceMise(ctx)
	if err != nil {
		b.log.Debug("no mise for the source search", "err", err)
		return "", false
	}
	// A private root per search lets searches run in parallel.
	if err := os.MkdirAll(b.home.Cache(), 0o700); err != nil {
		return "", false
	}
	root, err := os.MkdirTemp(b.home.Cache(), "source-search-")
	if err != nil {
		return "", false
	}
	defer os.RemoveAll(root) //nolint:errcheck // a temporary folder
	mi = mi.WithRoot(root)
	if reg, err := mi.Registry(ctx, p.Name); err == nil {
		for _, r := range reg {
			if strings.HasPrefix(r, "aqua:") || strings.HasPrefix(r, "github:") {
				cands = appendSource(cands, r)
			}
		}
	}
	plat, err := mise.PlatformName(string(b.platform))
	if err != nil {
		return "", false
	}
	for _, c := range cands {
		t := b.miseTool(p.Name, LockEntry{Version: p.Version, Source: c})
		locked, err := mi.Lock(ctx, []mise.Tool{t}, []string{plat})
		if err == nil && len(locked) == 1 && locked[0].Assets[plat].URL != "" {
			return c, true
		}
	}
	return "", false
}

// sourceMise gives the pinned mise for a source search. One caller at a
// time downloads it, and a caller that stops does not stop the download,
// so parallel searches with short timeouts still get it.
func (b *Bed) sourceMise(ctx context.Context) (*mise.Mise, error) {
	b.miseMu.Lock()
	defer b.miseMu.Unlock()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), miseDownloadTimeout)
	defer cancel()
	return b.mise(ctx, true)
}

// lockTrust asks the repository question for the tools of o before the
// lock changes.
func (b *Bed) lockTrust(ctx context.Context, o LockOptions, dry bool, rep *LockReport) error {
	set := b.Set()
	if len(o.Tools) > 0 {
		set = set.Only(o.Tools)
	}
	_, err := b.trustRepoSources(ctx, "lock", dry, set, &rep.Warnings)
	return err
}

// candidate gathers the facts of one tool: the lock entry and the copy.
func (b *Bed) candidate(ctx context.Context, ms []*manager.Manager, d Declared) lockCandidate {
	old, had := b.lock.Entry(d.Name)
	c := lockCandidate{name: d.Name, from: d.Spec.From, entry: old, had: had}
	c.entry.Assets = maps.Clone(old.Assets)
	c.entry.System = maps.Clone(old.System)
	c.entry.MCP = d.Spec.MCP
	path := b.findCopy(ctx, ms, d.Name)
	if path == "" {
		return c
	}
	pk, err := b.owner(ctx, ms, path)
	if err != nil || pk.Version == "" {
		return c
	}
	c.copy = pk
	fresh := b.entryOf(ctx, ms, pk, path, "")
	if fresh.Version != old.Version {
		c.entry.Assets = nil
	}
	c.entry.Version = fresh.Version
	if len(fresh.Bins) > 0 {
		c.entry.Bins = fresh.Bins
	}
	return c
}

// lockOne picks the source and locks the assets of one candidate. It gives
// the warnings.
func (b *Bed) lockOne(ctx context.Context, c *lockCandidate, platforms []Platform) []string {
	e := &c.entry
	if remoteMCPOnly(e) {
		return nil
	}
	switch {
	case c.from != "":
		e.Source = c.from
	case c.copy.Manager != "" && (e.Source == "" || !e.Source.UserSpace()):
		if src, err := b.FindSource(ctx, c.copy); err == nil {
			e.Source = src
		}
	}
	if e.Source.System() {
		e.Assets = nil
		if c.copy.Manager != "" && b.isSystem(ctx, c.copy.Manager) {
			if e.System == nil {
				e.System = map[string]string{}
			}
			e.System[c.copy.Manager] = c.copy.Name
		}
		return nil
	}
	if !e.Source.UserSpace() {
		if e.Version == "" && !b.repoSourceUntrusted(c.name) {
			return []string{fmt.Sprintf("%s: no copy here and no source: run `%s add %s --from <source>`", c.name, b.name, c.name)}
		}
		return nil
	}
	return b.lockAssets(ctx, c, platforms)
}

// lockAssets runs mise lock for one tool. A tool with no version locks the
// newest version of its source.
func (b *Bed) lockAssets(ctx context.Context, c *lockCandidate, platforms []Platform) []string {
	e := &c.entry
	if !e.Source.binary() && e.Version != "" {
		return nil
	}
	mi, err := b.mise(ctx, true)
	if err != nil {
		return []string{fmt.Sprintf("%s: %v", c.name, err)}
	}
	if len(platforms) == 0 {
		platforms = slices.Sorted(maps.Keys(e.Assets))
	}
	if len(platforms) == 0 {
		platforms = Platforms()
	}
	t := b.miseTool(c.name, LockEntry{Version: e.Version, Source: e.Source})
	if t.Version == "" {
		t.Version = "latest"
	}
	locked, err := mi.Lock(ctx, []mise.Tool{t}, misePlatforms(platforms))
	if err != nil {
		return []string{fmt.Sprintf("%s: %v", c.name, err)}
	}
	e.Version = locked[0].Version
	if e.Source.binary() {
		e.Assets = assetsOf(locked[0])
	}
	if e.Source.Backend() != "github" {
		return nil
	}
	reg, err := mi.Registry(ctx, c.name)
	if err != nil || (!slices.Contains(reg, string(e.Source)) && !slices.Contains(reg, "aqua:"+e.Source.Name())) {
		return []string{fmt.Sprintf("%s is not in a registry; check the source", e.Source)}
	}
	return nil
}

func (b *Bed) isSystem(ctx context.Context, name string) bool {
	ms, _ := b.managers(ctx) // detected already
	m := b.managerOf(ms, name)
	return m != nil && m.File().Kind == manager.KindSystem
}

// githubSources gives a github: source for each GitHub URL of the package.
// A Homebrew tap repository is no source.
func githubSources(ctx context.Context, m *manager.Manager, name string) []Source {
	found, err := m.Search(ctx, name)
	if err != nil {
		return nil
	}
	var out []Source
	for _, f := range found {
		for _, u := range f.URLs {
			if g := githubURL.FindStringSubmatch(u); g != nil && !strings.HasPrefix(g[2], "homebrew-") {
				out = appendSource(out, "github:"+g[1]+"/"+g[2])
			}
		}
	}
	return out
}

// misePlatforms maps platforms to mise names.
func misePlatforms(platforms []Platform) []string {
	var names []string
	for _, p := range platforms {
		if n, err := mise.PlatformName(string(p)); err == nil {
			names = append(names, n)
		}
	}
	return names
}

// assetsOf gives the sha256 assets of a locked mise tool. An asset with
// another checksum is not exact, so it stays out.
func assetsOf(t mise.Tool) map[Platform]Asset {
	out := map[Platform]Asset{}
	for n, a := range t.Assets {
		p, err := mise.FromPlatformName(n)
		sum, ok := strings.CutPrefix(a.Checksum, "sha256:")
		if err != nil || !ok || !sha256Hex.MatchString(sum) || a.URL == "" {
			continue
		}
		out[Platform(p)] = Asset{URL: a.URL, SHA256: sum}
	}
	return out
}

func appendSource(list []Source, s string) []Source {
	src, err := ParseSource(s)
	if err != nil || slices.Contains(list, src) {
		return list
	}
	return append(list, src)
}
