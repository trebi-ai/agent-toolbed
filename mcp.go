package toolbed

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/trebi-ai/agent-toolbed/harness"
	"github.com/trebi-ai/agent-toolbed/internal/fileedit"
	"github.com/trebi-ai/agent-toolbed/mcpauth"
)

// MCPKind is what an MCP server needs to run.
type MCPKind string

// The kinds of MCP server.
const (
	MCPStdio  MCPKind = "stdio"
	MCPOAuth  MCPKind = "oauth"
	MCPBearer MCPKind = "bearer"
	MCPHTTP   MCPKind = "http"
)

// MCPServer is one MCP server of a declared tool. Command and Args are
// what an app config runs. URL is the server address of a remote kind. Env
// holds names only.
type MCPServer struct {
	Tool      string       `json:"tool"`
	Name      string       `json:"name"`
	Kind      MCPKind      `json:"kind"`
	Command   string       `json:"command,omitempty"`
	Args      []string     `json:"args,omitempty"`
	URL       string       `json:"url,omitempty"`
	Env       []string     `json:"env,omitempty"`
	Harnesses []harness.ID `json:"harnesses,omitempty"`
	Layer     LayerName    `json:"layer"`
}

// MCPServersOptions limits MCPServers.
type MCPServersOptions struct {
	Tools []string
}

// MCPServers gives one server for each declared tool with an mcp part,
// from the user, include, and product layers, sorted by name.
func (b *Bed) MCPServers(_ context.Context, o MCPServersOptions) ([]MCPServer, error) {
	set := b.mcpSet()
	var names []string
	if len(o.Tools) == 0 {
		for _, d := range set.Tools() {
			if d.Spec.MCP != nil {
				names = append(names, d.Name)
			}
		}
	} else {
		for _, n := range o.Tools {
			d, ok := set.Lookup(n)
			if !ok || d.Spec.MCP == nil {
				return nil, fmt.Errorf("%w: %s has no mcp part", ErrNotFound, n)
			}
			if !slices.Contains(names, n) {
				names = append(names, n)
			}
		}
		slices.Sort(names)
	}
	out := make([]MCPServer, 0, len(names))
	for _, n := range names {
		d, _ := set.Lookup(n)
		out = append(out, b.mcpServer(d))
	}
	return out, nil
}

func (b *Bed) mcpSet() Set {
	var layers []Layer
	for _, l := range b.Set().Layers() {
		if l.Name == LayerRepo || l.Name == LayerNeeds {
			continue
		}
		layers = append(layers, l)
	}
	return Merge(layers...)
}

func (b *Bed) mcpServer(d Declared) MCPServer {
	s := d.Spec.MCP
	srv := MCPServer{
		Tool: d.Name, Name: d.Name, Env: slices.Clone(s.Env),
		Harnesses: slices.Clone(s.Harnesses), Layer: d.Layer,
	}
	if len(s.Command) > 0 {
		srv.Kind = MCPStdio
		if len(s.Env) > 0 {
			srv.Command = filepath.Join(b.home.Bin(), b.name)
			srv.Args = []string{"mcp", "exec", d.Name}
			return srv
		}
		first := s.Command[0]
		if _, ok := b.declaring(first); ok {
			first = filepath.Join(b.home.Bin(), first)
		}
		srv.Command = first
		srv.Args = slices.Clone(s.Command[1:])
		return srv
	}
	srv.URL = s.URL
	switch s.Auth {
	case MCPAuthOAuth:
		srv.Kind = MCPOAuth
		srv.Command = filepath.Join(b.home.Bin(), b.name)
		srv.Args = []string{"mcp", "connect", d.Name}
	case MCPAuthBearer:
		srv.Kind = MCPBearer
		srv.Command = filepath.Join(b.home.Bin(), b.name)
		srv.Args = []string{"mcp", "connect", d.Name}
	default:
		srv.Kind = MCPHTTP
	}
	return srv
}

// MCPExecOptions configures MCPExec.
type MCPExecOptions struct {
	Getenv func(string) string
}

// MCPExecPlan is the program, argv, and env of one local MCP server. Env
// holds NAME=value and is never printed or logged.
type MCPExecPlan struct {
	Path      string
	Argv      []string
	Env       []string `json:"-"`
	FromEnv   []string
	FromStore []string
}

// MCPExec resolves the command and fills the env names of a local MCP
// server. Getenv wins over the store. It never prints a value.
func (b *Bed) MCPExec(ctx context.Context, tool string, o MCPExecOptions) (MCPExecPlan, error) {
	d, ok := b.Set().Lookup(tool)
	if !ok || d.Spec.MCP == nil || len(d.Spec.MCP.Command) == 0 {
		return MCPExecPlan{}, fmt.Errorf("%w: %s has no mcp command", ErrNotFound, tool)
	}
	s := d.Spec.MCP
	path, ok := findMCPProgram(s.Command[0], b.home.Bin(), b.pathText())
	if !ok {
		return MCPExecPlan{}, fmt.Errorf("%w: %s", ErrCommandNotFound, s.Command[0])
	}
	plan := MCPExecPlan{Path: path, Argv: slices.Clone(s.Command)}
	var missing []string
	var store *mcpauth.Store
	var storeErr error
	for _, name := range s.Env {
		value := ""
		if o.Getenv != nil {
			value = o.Getenv(name)
		}
		if value != "" {
			plan.Env = append(plan.Env, name+"="+value)
			plan.FromEnv = append(plan.FromEnv, name)
			continue
		}
		if store == nil && storeErr == nil {
			store, storeErr = b.store()
		}
		if storeErr != nil {
			return MCPExecPlan{}, storeErr
		}
		v, err := store.Env(tool, name)
		if err == nil {
			plan.Env = append(plan.Env, name+"="+v)
			plan.FromStore = append(plan.FromStore, name)
			continue
		}
		if errors.Is(err, mcpauth.ErrNoValue) {
			missing = append(missing, name)
			continue
		}
		return MCPExecPlan{}, err
	}
	if len(missing) > 0 {
		return MCPExecPlan{}, fmt.Errorf("%w: %s has no value; run `%s login %s`",
			mcpauth.ErrNoValue, strings.Join(missing, ", "), b.name, tool)
	}
	return plan, nil
}

func findMCPProgram(name, bin, path string) (string, bool) {
	if filepath.IsAbs(name) || strings.ContainsRune(name, filepath.Separator) || strings.ContainsRune(name, '/') {
		return lookPath(name, path)
	}
	candidate := filepath.Join(bin, name)
	if st, err := os.Stat(candidate); err == nil && !st.IsDir() {
		return candidate, true
	}
	return lookPath(name, path)
}

// store opens the login store of the home once.
func (b *Bed) store() (*mcpauth.Store, error) {
	b.storeOnce.Do(func() {
		b.storeVal, b.storeErr = mcpauth.OpenStore(b.home.MCPAuth(), mcpauth.StoreOptions{
			Path: strings.Join(b.env.Path, string(os.PathListSeparator)),
			GOOS: b.platform.OS(),
		})
	})
	return b.storeVal, b.storeErr
}

// WhichMCP is the server of one tool and what each harness has for it.
type WhichMCP struct {
	Server MCPServer              `json:"server"`
	Layer  LayerName              `json:"layer"`
	Placed []harness.MCPPlacement `json:"placed"`
}

// WhichMCP gives the MCP server of a tool and its placements in each
// target harness.
func (b *Bed) WhichMCP(ctx context.Context, name string) (WhichMCP, error) {
	servers, err := b.MCPServers(ctx, MCPServersOptions{Tools: []string{name}})
	if err != nil {
		return WhichMCP{}, err
	}
	s := servers[0]
	placed, err := harness.LoadPlaced(b.home.Placed())
	if err != nil {
		return WhichMCP{}, err
	}
	ps, err := b.mcpStatusFor(ctx, []MCPServer{s}, nil, placed)
	if err != nil {
		return WhichMCP{}, err
	}
	return WhichMCP{Server: s, Layer: s.Layer, Placed: ps}, nil
}

// FoundMCP reads the MCP entries that the installed harness files have. It
// writes nothing.
func (b *Bed) FoundMCP(ctx context.Context) ([]harness.FoundMCP, error) {
	placed, err := harness.LoadPlaced(b.home.Placed())
	if err != nil {
		return nil, err
	}
	return harness.ReadMCP(b.Facts(), placed)
}

// mcpWant gives the harness entry of one server. A remote server that no
// app file runs uses the toolbed bridge for the desktop shape.
func (b *Bed) mcpWant(s MCPServer) harness.MCPEntry {
	e := harness.MCPEntry{Name: s.Name, Tool: s.Tool, Command: s.Command,
		Args: slices.Clone(s.Args), URL: s.URL}
	if e.URL != "" && e.Command == "" {
		e.Command = filepath.Join(b.home.Bin(), b.name)
		e.Args = []string{"mcp", "connect", s.Tool}
	}
	return e
}

// mcpTargets gives the installed MCP targets of one server, limited by a
// harness filter.
func (b *Bed) mcpTargets(server MCPServer, filter []harness.ID) []harness.ID {
	installed := b.Facts().InstalledIDs()
	var out []harness.ID
	for _, id := range harness.MCPTargets() {
		if !slices.Contains(installed, id) {
			continue
		}
		if len(filter) > 0 && !slices.Contains(filter, id) {
			continue
		}
		if len(server.Harnesses) > 0 && !slices.Contains(server.Harnesses, id) {
			continue
		}
		out = append(out, id)
	}
	return out
}

// mcpStatusFor gives the status of servers across their target harnesses.
func (b *Bed) mcpStatusFor(ctx context.Context, servers []MCPServer, filter []harness.ID, placed *harness.Placed) ([]harness.MCPPlacement, error) {
	if len(servers) == 0 {
		return nil, nil
	}
	facts := b.Facts()
	ed := fileedit.NewEditor(b.home.Backups(), b.env.Home, nil).DryRun()
	wantByTarget := map[harness.ID][]harness.MCPEntry{}
	var targets []harness.ID
	for _, s := range servers {
		for _, id := range b.mcpTargets(s, filter) {
			if !slices.Contains(targets, id) {
				targets = append(targets, id)
			}
			wantByTarget[id] = append(wantByTarget[id], b.mcpWant(s))
		}
	}
	slices.SortFunc(targets, func(a, c harness.ID) int {
		return slices.Index(harness.MCPTargets(), a) - slices.Index(harness.MCPTargets(), c)
	})
	var out []harness.MCPPlacement
	for _, id := range targets {
		f, ok := facts.MCPFile(id)
		if !ok {
			continue
		}
		cfg := harness.NewMCPConfig(f, ed, placed)
		ps, err := cfg.Status(ctx, wantByTarget[id])
		if err != nil {
			return nil, err
		}
		out = append(out, ps...)
	}
	return out, nil
}

// syncMCP writes the MCP entries into the harness files and records the
// names that the tool owns.
func (b *Bed) syncMCP(ctx context.Context, set Set, o SyncOptions, rep *SyncReport) error {
	dry := o.DryRun || b.dryRun
	var names []string
	mcpSet := b.mcpSet()
	for _, d := range set.Tools() {
		if d.Spec.MCP == nil {
			continue
		}
		if md, ok := mcpSet.Lookup(d.Name); ok && md.Spec.MCP != nil {
			names = append(names, d.Name)
		}
	}
	var servers []MCPServer
	if len(names) > 0 {
		var err error
		servers, err = b.MCPServers(ctx, MCPServersOptions{Tools: names})
		if err != nil {
			return err
		}
	}
	if !dry {
		if err := b.syncLockMCP(ctx, set); err != nil {
			return err
		}
	}
	return b.placeMCP(ctx, servers, o, rep)
}

// placeMCP applies the MCP entries of servers to each installed target.
func (b *Bed) placeMCP(ctx context.Context, servers []MCPServer, o SyncOptions, rep *SyncReport) error {
	dry := o.DryRun || b.dryRun
	var placed *harness.Placed
	save := func() error { return nil }
	var err error
	if dry {
		placed, err = harness.LoadPlaced(b.home.Placed())
	} else {
		placed, save, err = b.openPlaced(ctx, false)
	}
	if err != nil {
		return err
	}
	finished := false
	defer func() {
		if !finished {
			_ = save() // release the lock
		}
	}()
	facts := b.Facts()
	ed := fileedit.NewEditor(b.home.Backups(), b.env.Home, nil)
	if dry {
		ed = ed.DryRun()
	}
	for _, id := range mcpPlaceTargets(facts, o.Harnesses) {
		f, _ := facts.MCPFile(id)
		cfg := harness.NewMCPConfig(f, ed, placed)
		ps, err := cfg.Apply(ctx, b.mcpWantFor(servers, id))
		if err != nil {
			rep.Warnings = append(rep.Warnings, fmt.Sprintf("mcp %s: %v", id, err))
			continue
		}
		b.recordMCPPlacements(rep, ps)
	}
	if err := save(); err != nil {
		finished = true
		return err
	}
	finished = true
	return nil
}

func mcpPlaceTargets(facts harness.Facts, filter []harness.ID) []harness.ID {
	installed := facts.InstalledIDs()
	var out []harness.ID
	for _, id := range harness.MCPTargets() {
		if !slices.Contains(installed, id) || (len(filter) > 0 && !slices.Contains(filter, id)) {
			continue
		}
		if _, ok := facts.MCPFile(id); ok {
			out = append(out, id)
		}
	}
	return out
}

func (b *Bed) mcpWantFor(servers []MCPServer, id harness.ID) []harness.MCPEntry {
	var want []harness.MCPEntry
	for _, s := range servers {
		if len(s.Harnesses) > 0 && !slices.Contains(s.Harnesses, id) {
			continue
		}
		want = append(want, b.mcpWant(s))
	}
	return want
}

func (b *Bed) recordMCPPlacements(rep *SyncReport, ps []harness.MCPPlacement) {
	for _, p := range ps {
		rep.MCP = append(rep.MCP, p)
		b.emitMCPPlacement(p)
	}
}

func (b *Bed) emitMCPPlacement(p harness.MCPPlacement) {
	if p.Changed {
		b.emit(Event{Kind: EventMCPPlaced, Command: "sync", Tool: p.Name, Part: PartMCP,
			Harness: p.Harness, Text: fmt.Sprintf("mcp %s → %s", p.Name, p.Harness)})
	}
	switch p.State {
	case harness.MCPYours, harness.MCPEdited, harness.MCPManual, harness.MCPGap:
		b.emit(Event{Kind: EventNote, Command: "sync", Tool: p.Name, Part: PartMCP,
			Harness: p.Harness, Text: mcpNoteText(p)})
	}
}

func mcpNoteText(p harness.MCPPlacement) string {
	switch p.State {
	case harness.MCPYours:
		return fmt.Sprintf("mcp %s in %s is yours; it stays", p.Name, p.Harness)
	case harness.MCPEdited:
		return fmt.Sprintf("mcp %s in %s was edited; it stays", p.Name, p.Harness)
	case harness.MCPManual:
		return fmt.Sprintf("mcp %s in %s: add this entry by hand: %s", p.Name, p.Harness, strings.TrimSpace(p.Manual))
	case harness.MCPGap:
		return fmt.Sprintf("mcp %s: %s has no user MCP file; add it by hand", p.Name, p.Harness)
	}
	return ""
}

// syncLockMCP writes the declared MCP part into the lock entries.
func (b *Bed) syncLockMCP(ctx context.Context, set Set) error {
	unlock, err := b.beginWrite(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	changed := false
	mcpSet := b.mcpSet()
	for _, d := range set.Tools() {
		md, ok := mcpSet.Lookup(d.Name)
		if !ok {
			continue
		}
		old, had := b.lock.Entry(d.Name)
		spec := md.Spec.MCP
		if !had && spec == nil {
			continue
		}
		var cur *MCPSpec
		if had {
			cur = old.MCP
		}
		if mcpspecEqual(cur, spec) {
			continue
		}
		changed = true
		if had && spec == nil {
			e := old
			e.MCP = nil
			if e.Version == "" && len(e.Skills) == 0 {
				b.lock.Delete(d.Name)
			} else {
				b.lock.Set(d.Name, e)
			}
			continue
		}
		e := old
		e.MCP = spec.clone()
		b.lock.Set(d.Name, e)
	}
	if !changed {
		return nil
	}
	return b.lock.Save()
}

func (s *MCPSpec) clone() *MCPSpec {
	if s == nil {
		return nil
	}
	c := *s
	c.Command = slices.Clone(s.Command)
	c.Env = slices.Clone(s.Env)
	c.Scopes = slices.Clone(s.Scopes)
	c.Harnesses = slices.Clone(s.Harnesses)
	return &c
}

func mcpspecEqual(a, b *MCPSpec) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return reflect.DeepEqual(*a, *b)
}
