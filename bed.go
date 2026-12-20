package toolbed

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/trebi-ai/agent-toolbed/harness"
	"github.com/trebi-ai/agent-toolbed/internal/fileedit"
	"github.com/trebi-ai/agent-toolbed/internal/filelock"
	"github.com/trebi-ai/agent-toolbed/manager"
	"github.com/trebi-ai/agent-toolbed/mcpauth"
)

// Options configures a Bed. The library reads no env var: the caller gives
// the PATH, the work folder and Getenv.
type Options struct {
	// Home is the home folder of the tool.
	Home string
	// Config is the config file. Empty is <home>/toolbed.yaml. The lock is
	// next to it.
	Config string
	// Layers are the layer files of a product. The files in <home>/layers
	// are product layers too.
	Layers []LayerFile
	// WorkDir finds the repository file.
	WorkDir string
	// UserHome is the home folder of the user. The repository search stops
	// there, and "~" in a manager file is this folder.
	UserHome string
	// Needs are needs files. Together they are the needs layer.
	Needs []string
	// Path is the PATH of the caller.
	Path string
	// Getenv reads the env vars that the manager files name. Nil reads none.
	Getenv func(string) string
	// Managers replaces the built-in manager files. Nil uses them.
	Managers fs.FS
	// DryRun writes nothing.
	DryRun bool
	// ReadOnly refuses each change.
	ReadOnly bool
	// Platform is the platform to install for. Empty is the platform of
	// this build.
	Platform Platform
	// Name is the command line of the CLI in the hints, for example
	// "toolbed". Empty is toolbed.
	Name string
	// Self is the argv that a stub in <home>/bin runs. When the program is
	// named toolbed, <home>/bin/toolbed links to it.
	Self []string
	// HTTPClient downloads the pinned mise. Nil is http.DefaultClient.
	HTTPClient *http.Client
	// Mise is a mise program to use in place of the pinned release. Empty
	// downloads the pinned release when an install needs it.
	Mise   string
	Logger *slog.Logger
	// Asker answers the questions of the library. Nil gives ErrNeedsAnswer.
	Asker Asker
	// Events receives the progress events. Nil sends none.
	Events func(Event)
	// Hooks configures the hooks of the machine. Nil derives them from
	// the bed.
	Hooks *harness.HookOptions
	// Build is the version for the state manifest and the lock written_by.
	// Empty is the module version.
	Build string
	// GitHubAPI is the GitHub API root for the skill part. Empty is
	// https://api.github.com. The token comes from Getenv("GITHUB_TOKEN").
	GitHubAPI string
}

// Bed is the tools of this machine: the layers, the lock and the managers.
type Bed struct {
	home     Home
	cfg      *Config
	repoPath string
	repo     *RepoFile
	products []Layer
	needs    Layer
	// yoursIncludes are the include layers of the user file.
	yoursIncludes []Layer
	// badIncludes holds include problems for Doctor.
	badIncludes []Finding
	// includeErr is a parse or include error from loadIncludes.
	includeErr error
	lock       *Lock
	reg        *manager.Registry
	env        manager.Env
	dryRun     bool
	readOnly   bool
	platform   Platform
	name       string
	self       []string
	http       *http.Client
	miseProg   string
	log        *slog.Logger
	workDir    string
	asker      Asker
	events     func(Event)
	hookOpts   *harness.HookOptions
	// badManagers names the user manager files that do not parse. The
	// bed works without them, and Doctor reports them.
	badManagers error
	// build is the version of this build of the module, or empty.
	build string
	// githubAPI is the GitHub API root of the skill part.
	githubAPI string
	// skillTimeout bounds one skill command. Zero is 20 seconds.
	skillTimeout time.Duration

	msOnce sync.Once
	ms     []*manager.Manager
	msErr  error
	// miseMu lets one source search at a time download the pinned mise.
	miseMu sync.Mutex
	// storeOnce opens the login store of the home once.
	storeOnce sync.Once
	storeVal  *mcpauth.Store
	storeErr  error
	// loginsOnce opens the logins view once.
	loginsOnce sync.Once
	loginsVal  *Logins
}

// editable is a file that Add and Remove edit: the config or the
// repository file.
type editable interface {
	Path() string
	Bytes() ([]byte, error)
	Save() error
}

// AddOptions configures Add.
type AddOptions struct {
	From  Source
	State *StateSpec
	// ProjectFile adds the name to the repository file.
	ProjectFile bool
	// Copy is the copy to lock. Empty is the first copy on PATH.
	Copy string
	// NoInstall only records the tool. Without it, Add installs a tool
	// that has no copy here, unless auto_install is false.
	NoInstall bool
	// RepoRoot is the repository whose repository file gets the name with
	// ProjectFile. Empty is the repository of WorkDir.
	RepoRoot string
	// DryRun writes nothing, as Options.DryRun.
	DryRun bool
	// Skills writes this skills part of the tool entry.
	Skills *SkillSpec
	// NoSkills skips the probe for the skill standard.
	NoSkills bool
}

// RemoveOptions configures Remove.
type RemoveOptions struct {
	ProjectFile bool
	// Skills removes only the skill part and keeps the commands.
	Skills bool
	// MCP removes only the mcp part and keeps the commands.
	MCP bool
}

// Change is what Add or Remove changed, or would change with DryRun.
type Change struct {
	File    string       `json:"file"`
	Changed bool         `json:"changed"`
	Before  []byte       `json:"-"`
	After   []byte       `json:"-"`
	Lock    []LockChange `json:"lock,omitempty"`
	Notes   []string     `json:"notes,omitempty"`
	// Sync is the install of a tool that had no copy.
	Sync   *SyncReport   `json:"sync,omitempty"`
	Bin    *BinReport    `json:"bin,omitempty"`
	Skills []SkillResult `json:"skills,omitempty"`
}

// SkillProbe is what a CLI shows of the skill standard.
type SkillProbe struct {
	Standard bool            `json:"standard"`
	Setup    bool            `json:"setup"`
	Skills   []string        `json:"skills,omitempty"`
	Index    json.RawMessage `json:"index,omitempty"`
	hashes   map[string]string
}

// LockChange is one lock entry that changed. An empty From is a new entry;
// an empty To is a removed entry.
type LockChange struct {
	Tool      string `json:"tool"`
	From      string `json:"from,omitempty"`
	To        string `json:"to,omitempty"`
	Manager   string `json:"manager,omitempty"`
	Source    Source `json:"source,omitempty"`
	Platforms int    `json:"platforms,omitempty"`
}

// ListOptions limits List.
type ListOptions struct {
	// Needs is a needs file. Only its tools are listed.
	Needs string
	// Tools are tool names. Only these are listed.
	Tools []string
}

// Row is one tool of List. Version, InstalledBy and Path come live from
// this machine. Source comes from the lock or from the config.
type Row struct {
	Name        string      `json:"name"`
	Version     string      `json:"version,omitempty"`
	InstalledBy string      `json:"installed_by,omitempty"`
	Path        string      `json:"path,omitempty"`
	Source      Source      `json:"source,omitempty"`
	State       *StateSpec  `json:"state,omitempty"`
	Layer       LayerName   `json:"layer,omitempty"`
	Layers      []LayerName `json:"layers,omitempty"`
	Status      Status      `json:"status"`
	Notes       []string    `json:"notes,omitempty"`
	// Locked is the version of the lock entry.
	Locked   string       `json:"locked,omitempty"`
	Mismatch *Mismatch    `json:"mismatch,omitempty"`
	MCP      MCPKind      `json:"mcp,omitempty"`
	Login    *LoginResult `json:"login,omitempty"`
}

// Status is the state of a tool on this machine.
type Status string

// Which tells where a command comes from. Path is the first copy on PATH,
// the one that runs. Copies are all copies on PATH; the Path of each is the
// file.
type Which struct {
	Command  string            `json:"command"`
	Path     string            `json:"path,omitempty"`
	Version  string            `json:"version,omitempty"`
	Manager  string            `json:"manager,omitempty"`
	Package  string            `json:"package,omitempty"`
	Declared bool              `json:"declared"`
	Layer    LayerName         `json:"layer,omitempty"`
	Tool     string            `json:"tool,omitempty"`
	Source   Source            `json:"source,omitempty"`
	Link     string            `json:"link,omitempty"`
	Status   Status            `json:"status"`
	Copies   []manager.Package `json:"copies,omitempty"`
}

const (
	StatusPresent     Status = "present"
	StatusMissing     Status = "missing"
	StatusNoSource    Status = "no_source"
	StatusNotDeclared Status = "not_declared"
	// StatusMismatch is a copy whose version the lock does not accept.
	StatusMismatch Status = "mismatch"
	// StatusTwoCopies is a mismatch where pin --keep kept the locked
	// version as a second copy.
	StatusTwoCopies Status = "two_copies"
)

// NoteEmulated is the note of List for a tool that runs the build of the
// fallback platform, for example an x64 build on windows-arm64.
const NoteEmulated = "emulated: the lock has an x64 build only"

// noCopyNote starts the note of Add for a tool with no copy.
const noCopyNote = "not on this machine"

var ErrReadOnly = errors.New("toolbed: read-only mode: this command changes nothing")

// Open loads the config, the layers, the repository file of WorkDir, the
// needs files, the lock and the manager files. It runs no manager yet.
func Open(_ context.Context, o Options) (*Bed, error) {
	home := NewHome(o.Home)
	b := &Bed{home: home, dryRun: o.DryRun, readOnly: o.ReadOnly, log: cmp.Or(o.Logger, slog.Default()),
		platform: cmp.Or(o.Platform, CurrentPlatform()), name: cmp.Or(o.Name, "toolbed"),
		self: slices.Clone(o.Self), http: o.HTTPClient, miseProg: o.Mise, workDir: o.WorkDir,
		build: cmp.Or(o.Build, moduleVersion()), asker: o.Asker, events: o.Events, hookOpts: o.Hooks,
		githubAPI: cmp.Or(o.GitHubAPI, "https://api.github.com")}
	b.log = b.log.With("source", "toolbed")
	b.env = manager.Env{Home: o.UserHome, Path: filepath.SplitList(o.Path), GOOS: b.platform.OS(), Getenv: o.Getenv}
	cfgPath := cmp.Or(o.Config, home.Config())
	if err := b.load(cfgPath, o.WorkDir, o.UserHome); err != nil {
		return nil, err
	}
	if err := b.loadProducts(o.Layers); err != nil {
		return nil, err
	}
	b.needs = Layer{Name: LayerNeeds, Tools: map[string]ToolSpec{}}
	for _, p := range o.Needs {
		rf, err := LoadRepoFile(p)
		if err != nil {
			return nil, err
		}
		for _, n := range rf.Needs {
			if _, ok := b.needs.Tools[n]; !ok {
				b.needs.Tools[n] = ToolSpec{}
			}
		}
		for name, spec := range rf.Tools {
			if cur, ok := b.needs.Tools[name]; !ok || cur.Skills == nil {
				b.needs.Tools[name] = spec
			}
		}
		b.needs.Path = cmp.Or(b.needs.Path, p)
	}
	reg, err := manager.Load(o.Managers, home.Managers())
	if reg == nil {
		return nil, err
	}
	if err != nil {
		b.badManagers = err
		b.log.Warn("a manager file does not parse; run doctor", "err", err)
	}
	b.reg = reg
	return b, nil
}

// Home gives the home of the bed.
func (b *Bed) Home() Home { return b.home }

// Facts gives the vendor facts of the harnesses: their config folders,
// skill folders, and user MCP files.
func (b *Bed) Facts() harness.Facts {
	return harness.NewFacts(b.env.Home, b.platform.OS(), b.env.Getenv)
}

// Placed opens the record of the entries that the tool writes outside the
// home. It takes the write lock and gives a save function that saves the
// record and releases the lock. A dry run gives a save function that only
// releases the lock.
func (b *Bed) Placed(ctx context.Context) (*harness.Placed, func() error, error) {
	return b.openPlaced(ctx, b.dryRun)
}

// Managers gives the managers that this machine has. It runs the detect
// command of each manager file once.
func (b *Bed) Managers(ctx context.Context) ([]*manager.Manager, error) { return b.managers(ctx) }

// Set gives the merged layers, limited by layers: in the config.
func (b *Bed) Set() Set {
	var out []Layer
	for _, l := range b.allLayers() {
		if len(b.cfg.Layers) == 0 || slices.Contains(b.cfg.Layers, l.Name) {
			out = append(out, l)
		}
	}
	return Merge(out...)
}

// ManagerLabel gives the label of a manager, for example Homebrew for brew.
func (b *Bed) ManagerLabel(name string) string {
	for _, f := range b.reg.Files() {
		if f.Name == name {
			return f.DisplayName()
		}
	}
	return name
}

// Add adds the tool to the user file, or to the repository file with
// ProjectFile. With a copy on this machine, it locks the version, the
// commands and the source of the copy. Without o.Skills or o.NoSkills it
// probes the first command for the skill standard and asks to add its
// skills part.
func (b *Bed) Add(ctx context.Context, name string, o AddOptions) (Change, error) { //nolint:gocyclo // one branch per add part and option
	if err := b.checkAdd(name, o); err != nil {
		return Change{}, err
	}
	if o.Copy == "" {
		copy, err := b.pickCopy(ctx, name)
		if err != nil {
			return Change{}, err
		}
		o.Copy = copy
	}
	var ch Change
	found := false
	dry := b.dryRun || o.DryRun
	err := b.change(ctx, o.ProjectFile, o.RepoRoot, dry, func(f editable) error {
		var err error
		ch.File = f.Path()
		ch.Before, _ = f.Bytes() // Bytes never fails
		if rf, ok := f.(*RepoFile); ok {
			if o.Skills != nil {
				ch.Changed, err = rf.SetSkill(name, *o.Skills)
			} else {
				ch.Changed, err = rf.Add(name)
			}
		} else {
			ch.Changed, err = b.cfg.Add(name, ToolSpec{From: o.From, State: o.State, Skills: o.Skills})
		}
		if err != nil {
			return err
		}
		ch.After, _ = f.Bytes() // Bytes never fails
		found, err = b.lockCopy(ctx, name, o, &ch)
		return err
	})
	if err != nil || dry {
		return ch, err
	}
	if !found && !o.NoInstall && b.autoInstall() {
		ch.Notes = slices.DeleteFunc(ch.Notes, func(n string) bool { return strings.HasPrefix(n, noCopyNote) })
		rep, err := b.Sync(ctx, SyncOptions{Tools: []string{name}, Parts: []Part{PartCommands}})
		ch.Sync, ch.Bin = &rep, &rep.Bin
		if err != nil {
			return ch, err
		}
	}
	if o.Skills == nil && !o.NoSkills {
		if err := b.addDetectSkills(ctx, name, o, &ch); err != nil {
			return ch, err
		}
	}
	if !o.NoInstall {
		rep, err := b.Sync(ctx, SyncOptions{Tools: []string{name}, Parts: []Part{PartSkills}})
		if err != nil {
			return ch, err
		}
		ch.Skills = rep.Skills
		if ch.Sync != nil {
			ch.Sync.Skills = append(ch.Sync.Skills, rep.Skills...)
			ch.Sync.SkillNotes = append(ch.Sync.SkillNotes, rep.SkillNotes...)
		}
	}
	if ch.Sync == nil {
		rep, err := b.Reconcile(ctx)
		ch.Bin = &rep
		return ch, err
	}
	return ch, nil
}

// ProbeSkills runs the skill standard commands of a CLI. A failed command is
// no error: it gives Standard false.
func (b *Bed) ProbeSkills(ctx context.Context, command string) (SkillProbe, error) {
	var out SkillProbe
	prog, err := b.env.LookPath(command)
	if err != nil {
		return out, nil
	}
	env := b.probeEnv()
	if data, ok := b.runProbe(ctx, prog, []string{"skills", "--json"}, 3*time.Second, env); ok {
		trimmed := bytes.TrimSpace(data)
		var obj map[string]json.RawMessage
		if len(trimmed) > 0 && trimmed[0] == '{' && json.Unmarshal(trimmed, &obj) == nil {
			out.Standard = true
			out.Index = append(json.RawMessage(nil), trimmed...)
		}
	}
	cache := filepath.Join(b.home.Cache(), "skills")
	if err := os.MkdirAll(cache, 0o700); err != nil {
		return out, fmt.Errorf("make %s: %w", cache, err)
	}
	dir, err := os.MkdirTemp(cache, "probe-")
	if err != nil {
		return out, fmt.Errorf("make a probe folder: %w", err)
	}
	defer os.RemoveAll(dir) //nolint:errcheck // a temporary folder
	wait := b.skillTimeout
	if wait <= 0 {
		wait = skillWaitDefault
	}
	if _, ok := b.runProbe(ctx, prog, []string{"skills", "--setup", dir}, wait, env); ok {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return out, fmt.Errorf("read %s: %w", dir, err)
		}
		var skills []string
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			if _, err := os.Stat(filepath.Join(dir, e.Name(), "SKILL.md")); err == nil {
				skills = append(skills, e.Name())
			}
		}
		slices.Sort(skills)
		if len(skills) > 0 {
			out.Setup = true
			out.Skills = skills
			out.hashes = probeSkillHashes(dir, skills)
		}
	}
	return out, nil
}

// Remove removes the tool from the user file, or from the repository file
// with ProjectFile. It removes the lock entry when no other layer names the
// tool. It never uninstalls a copy.
func (b *Bed) Remove(ctx context.Context, name string, o RemoveOptions) (Change, error) {
	if err := b.writable(); err != nil {
		return Change{}, err
	}
	d, _ := b.Set().Lookup(name)
	oldEntry, hadEntry := b.lock.Entry(name)
	var ch Change
	err := b.change(ctx, o.ProjectFile, "", b.dryRun, func(f editable) error {
		return b.editRemove(f, name, o, oldEntry, hadEntry, &ch)
	})
	if err != nil || b.dryRun {
		return ch, err
	}
	if ch.Changed {
		if err := b.removeStoredSkills(name, d, oldEntry, o.Skills); err != nil {
			return ch, err
		}
	}
	rep, err := b.Reconcile(ctx)
	ch.Bin = &rep
	if err == nil && ch.Changed {
		var srep SyncReport
		if err = b.placeSkills(ctx, b.Set(), SyncOptions{}, &srep); err == nil {
			servers, serr := b.MCPServers(ctx, MCPServersOptions{})
			if serr != nil {
				return ch, serr
			}
			err = b.placeMCP(ctx, servers, SyncOptions{}, &srep)
		}
	}
	return ch, err
}

// List gives one row for each declared tool, sorted by name. A name of
// o.Tools that no layer declares gets a row with the status not_declared.
func (b *Bed) List(ctx context.Context, o ListOptions) ([]Row, error) { //nolint:gocyclo // one branch per list field
	set := b.Set()
	if o.Needs != "" {
		rf, err := LoadRepoFile(o.Needs)
		if err != nil {
			return nil, err
		}
		set = set.Only(rf.Needs)
	}
	if len(o.Tools) > 0 {
		set = set.Only(o.Tools)
	}
	ms, err := b.managers(ctx)
	if err != nil {
		return nil, err
	}
	st, err := loadMachine(b.home.Machine())
	if err != nil {
		return nil, err
	}
	pins := b.runtimePins(set.Tools())
	placed, err := harness.LoadPlaced(b.home.Placed())
	if err != nil {
		return nil, err
	}
	placedTools := map[string]bool{}
	for _, m := range placed.MCP {
		placedTools[m.Tool] = true
	}
	cached, err := b.Logins().Cached()
	if err != nil {
		return nil, err
	}
	oauthLive := map[string]MCPStatus{}
	if statuses, serr := b.Logins().MCPStatus(ctx, nil); serr == nil {
		for _, st := range statuses {
			if st.Kind == MCPOAuth {
				oauthLive[st.Tool] = st
			}
		}
	}
	rows := []Row{}
	for _, d := range set.Tools() {
		row := b.listRow(ctx, d, ms, st, pins, placedTools)
		if lr, ok := cached[d.Name]; ok {
			lr.Tool = d.Name
			if st, ok := oauthLive[d.Name]; ok && lr.Kind == LoginOAuth {
				switch {
				case st.Status.LoggedIn && lr.State == LoginOK:
					lr.Detail = expiryDetail(st.Status.Expiry)
				case st.Status.Ended != nil:
					lr.State = LoginEnded
					lr.Detail = st.Status.Ended.Reason
					lr.Fix = fmt.Sprintf("%s mcp login %s", b.name, d.Name)
				}
			}
			row.Login = &lr
		} else if st, ok := oauthLive[d.Name]; ok && (st.Status.LoggedIn || st.Status.Ended != nil) {
			lr := LoginResult{Tool: d.Name, Kind: LoginOAuth}
			if st.Status.LoggedIn {
				lr.State, lr.Detail = LoginOK, expiryDetail(st.Status.Expiry)
			} else {
				lr.State, lr.Detail = LoginEnded, st.Status.Ended.Reason
				lr.Fix = fmt.Sprintf("%s mcp login %s", b.name, d.Name)
			}
			row.Login = &lr
		}
		rows = append(rows, row)
	}
	for _, n := range o.Tools {
		if _, ok := set.Lookup(n); !ok {
			row := Row{Name: n}
			b.fillCopy(ctx, ms, &row, []string{n})
			row.Status = StatusNotDeclared
			rows = append(rows, row)
		}
	}
	return rows, nil
}

// Which finds each copy of command on PATH, except in <home>/bin. The first
// copy is the one that runs. A command that is not found is no error: then
// Status is missing or not_declared.
func (b *Bed) Which(ctx context.Context, command string) (Which, error) {
	w := Which{Command: command, Status: StatusNotDeclared}
	if d, ok := b.declaring(command); ok {
		w.Declared, w.Tool, w.Layer, w.Source, w.Status = true, d.Name, d.Layer, b.source(d), StatusMissing
	}
	if link := NewBin(b.home.Bin(), b.self).file(command); exists(link) {
		w.Link = link
	}
	ms, err := b.managers(ctx)
	if err != nil {
		return w, err
	}
	for _, p := range b.env.FindAll(command, b.home.Bin()) {
		pk, err := b.owner(ctx, ms, p)
		if err != nil {
			return w, err
		}
		pk.Path = p
		w.Copies = append(w.Copies, pk)
	}
	if len(w.Copies) == 0 {
		return w, nil
	}
	first := w.Copies[0]
	w.Path, w.Version, w.Manager, w.Package = first.Path, first.Version, first.Manager, first.Name
	if w.Declared {
		w.Status = StatusPresent
	}
	return w, nil
}

// addDetectSkills probes the first command and asks to add its skills part.
func (b *Bed) addDetectSkills(ctx context.Context, name string, o AddOptions, ch *Change) error {
	d, ok := b.Set().Lookup(name)
	if !ok {
		return nil
	}
	cmds := b.commands(d)
	if len(cmds) == 0 {
		cmds = []string{name}
	}
	cmd := cmds[0]
	probe, err := b.ProbeSkills(ctx, cmd)
	if err != nil {
		return err
	}
	if probe.Setup {
		word := "skills"
		if len(probe.Skills) == 1 {
			word = "skill"
		}
		q := Question{Kind: AskAddSkills, Subject: name, Default: true,
			Text: fmt.Sprintf("skills: %s skills --setup gives %d %s (%s). Add the skills part?",
				cmd, len(probe.Skills), word, strings.Join(probe.Skills, ", ")),
			Detail: slices.Clone(probe.Skills)}
		okAsk, err := b.confirm(ctx, q)
		if errors.Is(err, ErrNeedsAnswer) {
			ch.Notes = append(ch.Notes, fmt.Sprintf("add the skills with: %s add %s --skills setup", b.name, name))
		} else if err != nil {
			return err
		} else if okAsk {
			spec := SkillSpec{Command: []string{cmd, "skills", "--setup", "{dir}"}}
			if err := b.addSkillsPart(ctx, name, spec, o, ch); err != nil {
				return err
			}
		}
	}
	return b.addDetectParts(ctx, name, cmd, probe.Index, o, ch)
}

// probeInfo is what the skills --json command tree of a tool declares.
type probeInfo struct {
	mcp        bool
	authLogin  bool
	authImport bool
	authStatus bool
}

// parseProbeIndex reads the command tree of skills --json. It accepts the
// node names or paths in keys, string lists, or name and command values.
func parseProbeIndex(raw json.RawMessage) probeInfo { //nolint:gocyclo // one branch per shape of the index
	var info probeInfo
	if len(raw) == 0 {
		return info
	}
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return info
	}
	addTokens := func(tokens []string) {
		for i, t := range tokens {
			if t == "mcp" {
				info.mcp = true
			}
			if t == "auth" && i+1 < len(tokens) {
				switch tokens[i+1] {
				case "login":
					info.authLogin = true
				case "import":
					info.authImport = true
				case "status":
					info.authStatus = true
				}
			}
		}
	}
	skipKeys := map[string]bool{
		"name": true, "path": true, "command": true, "cmd": true, "use": true,
		"usage": true, "args_usage": true, "description": true, "aliases": true,
		"marks": true, "flags": true, "bin": true, "version": true, "skills": true,
		"topics": true,
	}
	metaKeys := []string{"path", "name", "command", "cmd", "use"}
	var walk func(path []string, v any)
	walk = func(path []string, v any) {
		switch x := v.(type) {
		case map[string]any:
			nodePath := slices.Clone(path)
			for _, key := range metaKeys {
				s, ok := x[key].(string)
				if !ok || s == "" {
					continue
				}
				toks := commandTokens(s)
				addTokens(append(slices.Clone(path), toks...))
				if key == "path" || len(nodePath) == len(path) {
					nodePath = append(slices.Clone(path), toks...)
				}
			}
			for k, val := range x {
				if skipKeys[k] {
					continue
				}
				if k == "commands" {
					walk(nodePath, val)
					continue
				}
				childPath := append(slices.Clone(nodePath), commandTokens(k)...)
				addTokens(childPath)
				walk(childPath, val)
			}
		case []any:
			for _, el := range x {
				if s, ok := el.(string); ok {
					addTokens(append(slices.Clone(path), commandTokens(s)...))
					continue
				}
				walk(path, el)
			}
		}
	}
	walk(nil, v)
	return info
}

func commandTokens(s string) []string {
	fields := strings.FieldsFunc(s, func(r rune) bool {
		return r == '/' || r == ' ' || r == '\t' || r == '\n' || r == '\r'
	})
	var out []string
	for _, f := range fields {
		f = strings.Trim(f, "`'\"/.,;:()[]{}")
		if f != "" && !strings.HasPrefix(f, "-") {
			out = append(out, strings.ToLower(f))
		}
	}
	return out
}

// addDetectParts asks to add the MCP server and login parts of the probe
// index.
func (b *Bed) addDetectParts(ctx context.Context, name, cmd string, raw json.RawMessage, o AddOptions, ch *Change) error { //nolint:gocyclo,funlen // one branch per part and answer
	info := parseProbeIndex(raw)
	if !info.mcp && (!info.authStatus || (!info.authLogin && !info.authImport)) {
		return nil
	}
	if o.ProjectFile {
		ch.Notes = append(ch.Notes, fmt.Sprintf("add the mcp and login parts to %s in %s", name, b.home.Config()))
		return nil
	}
	if info.mcp {
		ok, err := b.confirm(ctx, Question{Kind: AskAddMCP, Subject: name, Default: true,
			Text: fmt.Sprintf("mcp %s mcp: add it?", cmd)})
		switch {
		case errors.Is(err, ErrNeedsAnswer):
			ch.Notes = append(ch.Notes, fmt.Sprintf("add the mcp part: mcp: {command: [%s, mcp]}", cmd))
		case err != nil:
			return err
		case ok:
			spec := MCPSpec{Command: []string{cmd, "mcp"}}
			if err := b.change(ctx, false, o.RepoRoot, false, func(f editable) error {
				c, ok := f.(*Config)
				if !ok {
					return nil
				}
				changed, err := c.SetMCP(name, spec)
				if err != nil {
					return err
				}
				if changed {
					ch.Changed = true
					ch.File = f.Path()
					ch.After, _ = f.Bytes() // Bytes never fails
				}
				return nil
			}); err != nil {
				return err
			}
		}
	}
	if info.authStatus && (info.authLogin || info.authImport) {
		verb := "login"
		if info.authImport && !info.authLogin {
			verb = "import"
		}
		ok, err := b.confirm(ctx, Question{Kind: AskAddLogin, Subject: name, Default: true,
			Text: fmt.Sprintf("login %s auth %s: add it?", cmd, verb)})
		switch {
		case errors.Is(err, ErrNeedsAnswer):
			ch.Notes = append(ch.Notes, fmt.Sprintf("add the login part: login: [%s, auth, %s] check: [%s, auth, status]", cmd, verb, cmd))
			return nil
		case err != nil:
			return err
		case !ok:
			return nil
		}
		login := []string{cmd, "auth", verb}
		check := []string{cmd, "auth", "status"}
		if err := b.change(ctx, false, o.RepoRoot, false, func(f editable) error {
			c, ok := f.(*Config)
			if !ok {
				return nil
			}
			changed, err := c.Add(name, ToolSpec{Login: login, Check: check})
			if err != nil {
				return err
			}
			if changed {
				ch.Changed = true
				ch.File = f.Path()
				ch.After, _ = f.Bytes() // Bytes never fails
			}
			return nil
		}); err != nil {
			return err
		}
		run, err := b.confirm(ctx, Question{Kind: AskRunLogin, Subject: name, Default: true, Text: "run it now?"})
		switch {
		case errors.Is(err, ErrNeedsAnswer):
			ch.Notes = append(ch.Notes, fmt.Sprintf("run the login with: %s login %s", b.name, name))
		case err != nil:
			return err
		case run:
			if _, err := b.Logins().Login(ctx, LoginOptions{Tools: []string{name}}); err != nil {
				return err
			}
		}
	}
	return nil
}

// addSkillsPart writes the skills part into the target file.
func (b *Bed) addSkillsPart(ctx context.Context, name string, spec SkillSpec, o AddOptions, ch *Change) error {
	return b.change(ctx, o.ProjectFile, o.RepoRoot, false, func(f editable) error {
		var changed bool
		var err error
		switch x := f.(type) {
		case *RepoFile:
			changed, err = x.SetSkill(name, spec)
		default:
			changed, err = b.cfg.SetSkill(name, spec)
		}
		if err != nil {
			return err
		}
		if changed {
			ch.Changed = true
			ch.File = f.Path()
			ch.After, _ = f.Bytes() // Bytes never fails
		}
		return nil
	})
}

// probeEnv gives the env of a probe command: the PATH of the bed and the
// HOME of the user as Options.UserHome.
func (b *Bed) probeEnv() []string {
	env := slices.DeleteFunc(os.Environ(), func(e string) bool {
		k, _, _ := strings.Cut(e, "=")
		return k == "PATH" || k == "HOME" || k == "USERPROFILE"
	})
	env = append(env, "PATH="+b.pathText())
	if b.env.Home != "" {
		env = append(env, "HOME="+b.env.Home, "USERPROFILE="+b.env.Home)
	}
	return env
}

// runProbe runs one probe command with a timeout.
func (b *Bed) runProbe(ctx context.Context, prog string, args []string, timeout time.Duration, env []string) ([]byte, bool) {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, prog, args...)
	cmd.Env = env
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = io.Discard
	cmd.WaitDelay = 100 * time.Millisecond
	if err := cmd.Run(); err != nil {
		return nil, false
	}
	return stdout.Bytes(), true
}

// checkAdd checks the name and the options of Add.
func (b *Bed) checkAdd(name string, o AddOptions) error {
	if err := b.writable(); err != nil {
		return err
	}
	if err := checkName(name); err != nil {
		return err
	}
	if o.ProjectFile && (o.From != "" || o.State != nil) {
		return fmt.Errorf("%w: --from and --state go to toolbed.yaml; the repository file holds only names", ErrInvalid)
	}
	if o.Skills != nil {
		if err := o.Skills.validate(); err != nil {
			return fmt.Errorf("%w: %s", ErrInvalid, detail(err))
		}
		if o.ProjectFile {
			if err := validateRepoSkill(*o.Skills); err != nil {
				return err
			}
		}
	}
	return nil
}

func (b *Bed) load(cfgPath, workDir, userHome string) error {
	cfg, err := LoadConfig(cfgPath)
	if err != nil {
		return err
	}
	lock, err := LoadLock(filepath.Join(filepath.Dir(cfgPath), "toolbed.lock"))
	if err != nil {
		return err
	}
	lock.build = b.build
	b.cfg, b.lock = cfg, lock
	owner := Layer{Name: LayerYours, Label: filepath.Base(cfg.Path()), Path: absPath(cfg.Path()), Tools: cfg.layerTools()}
	seen := map[string]bool{filepath.Clean(owner.Path): true}
	b.yoursIncludes = b.loadIncludes(owner, cfg, seen, 0)
	if b.includeErr != nil {
		return b.includeErr
	}
	if workDir == "" {
		return nil
	}
	p, ok, err := FindRepoFile(workDir, userHome)
	if err != nil {
		return err
	}
	b.repoPath = p
	if ok {
		if b.repo, err = LoadRepoFile(p); err != nil {
			return err
		}
	}
	return nil
}

// loadProducts reads the layer files of the product, then the files in
// <home>/layers that the product did not name.
func (b *Bed) loadProducts(files []LayerFile) error {
	found, err := filepath.Glob(filepath.Join(b.home.Layers(), "*.yaml"))
	if err != nil {
		return fmt.Errorf("read %s: %w", b.home.Layers(), err)
	}
	slices.Sort(found)
	for _, p := range found {
		if !slices.ContainsFunc(files, func(f LayerFile) bool { return absPath(f.Path) == p }) {
			files = append(files, LayerFile{Name: LayerProduct, Label: strings.TrimSuffix(filepath.Base(p), ".yaml"), Path: p})
		}
	}
	for _, f := range files {
		p := absPath(f.Path)
		c, err := LoadConfig(p)
		if err != nil {
			return err
		}
		skillsDir := ""
		if f.SkillsDir != "" {
			skillsDir = absPath(f.SkillsDir)
		}
		owner := Layer{Name: cmp.Or(f.Name, LayerProduct), Label: f.Label, Path: p, SkillsDir: skillsDir, Tools: c.layerTools()}
		b.products = append(b.products, owner)
		seen := map[string]bool{p: true}
		b.products = append(b.products, b.loadIncludes(owner, c, seen, 0)...)
		if b.includeErr != nil {
			return b.includeErr
		}
	}
	return nil
}

// absPath gives path clean and absolute.
func absPath(p string) string {
	if abs, err := filepath.Abs(p); err == nil {
		return filepath.Clean(abs)
	}
	return filepath.Clean(p)
}

// loadIncludes reads the include layers of c after owner. It records a
// missing file, a cycle and an absolute path for Doctor. A parse or resolve
// error is stored in includeErr.
func (b *Bed) loadIncludes(owner Layer, c *Config, seen map[string]bool, depth int) []Layer {
	if depth >= 8 {
		return nil
	}
	ownerPath := absPath(owner.Path)
	var out []Layer
	for _, inc := range c.Include {
		raw := string(inc)
		if filepath.IsAbs(raw) {
			b.badIncludes = append(b.badIncludes, Finding{Subject: raw, Level: LevelNote, Text: "the include is an absolute path: " + raw})
		}
		p, err := inc.Resolve(filepath.Dir(ownerPath), b.env.Home, b.home.Sets())
		if err != nil {
			if b.includeErr == nil {
				b.includeErr = fmt.Errorf("%s: include %q: %w", ownerPath, raw, err)
			}
			return out
		}
		p = absPath(p)
		if seen[p] {
			b.badIncludes = append(b.badIncludes, Finding{Subject: raw, Level: LevelNote, Text: "the include repeats in the chain: cycle skipped: " + raw})
			continue
		}
		seen[p] = true
		if _, err := os.Stat(p); errors.Is(err, fs.ErrNotExist) {
			b.badIncludes = append(b.badIncludes, Finding{Subject: raw, Level: LevelProblem, Text: "the include file is not there: " + p})
			out = append(out, Layer{Name: LayerInclude, Label: raw, Path: p, Parent: ownerPath, Tools: map[string]ToolSpec{}})
			continue
		} else if err != nil {
			if b.includeErr == nil {
				b.includeErr = fmt.Errorf("stat %s: %w", p, err)
			}
			return out
		}
		cc, err := LoadConfig(p)
		if err != nil {
			if b.includeErr == nil {
				b.includeErr = err
			}
			return out
		}
		child := Layer{Name: LayerInclude, Label: raw, Path: p, Parent: ownerPath, Tools: cc.layerTools()}
		out = append(out, child)
		out = append(out, b.loadIncludes(child, cc, seen, depth+1)...)
		if b.includeErr != nil {
			return out
		}
	}
	return out
}

// allLayers gives every layer in the order of priority. The repository
// layer keeps the from of an entry only when the person trusts that
// source; a needs layer keeps its from.
func (b *Bed) allLayers() []Layer {
	out := []Layer{{Name: LayerYours, Label: filepath.Base(b.cfg.Path()), Path: absPath(b.cfg.Path()), Tools: b.cfg.layerTools()}}
	out = append(out, b.yoursIncludes...)
	out = append(out, b.products...)
	if b.repo != nil {
		tools := map[string]ToolSpec{}
		for _, n := range b.repo.Needs {
			tools[n] = ToolSpec{}
		}
		for name, spec := range b.repo.Tools {
			if spec.From != "" && !b.repoSourceTrusted(name, spec.From) {
				spec.From = ""
			}
			tools[name] = spec
		}
		out = append(out, Layer{Name: LayerRepo, Label: RepoFileName, Path: b.repo.Path(), Tools: tools})
	}
	if len(b.needs.Tools) > 0 {
		out = append(out, b.needs)
	}
	return out
}

// repoSourceTrusted is true when the trust record of this machine allows
// the source that the repository file names for tool. It reads the record
// on each call, so a change of another command counts at once.
func (b *Bed) repoSourceTrusted(tool string, src Source) bool {
	if b.repo == nil || b.repoPath == "" {
		return false
	}
	t, err := LoadTrust(b.home.Trust())
	if err != nil {
		return false // a record that does not parse trusts nothing
	}
	return t.AllowsTool(filepath.Dir(b.repoPath), tool, src)
}

// repoSourceUntrusted is true when the repository file names a source for
// tool and the person did not trust it.
func (b *Bed) repoSourceUntrusted(tool string) bool {
	if b.repo == nil {
		return false
	}
	src := b.repo.Tools[tool].From
	return src != "" && !b.repoSourceTrusted(tool, src)
}

func (b *Bed) managers(ctx context.Context) ([]*manager.Manager, error) {
	b.msOnce.Do(func() { b.ms, b.msErr = b.reg.Detect(ctx, b.env) })
	return b.ms, b.msErr
}

// owner gives the package of a copy. A copy with no owner gives a package
// with no manager.
func (b *Bed) owner(ctx context.Context, ms []*manager.Manager, path string) (manager.Package, error) {
	pk, ok, err := manager.OwnerOf(ctx, ms, path)
	if err != nil {
		return manager.Package{}, fmt.Errorf("owner of %s: %w", path, err)
	}
	if !ok {
		return manager.Package{Name: commandName(path)}, nil
	}
	return pk, nil
}

func (b *Bed) managerOf(ms []*manager.Manager, name string) *manager.Manager {
	for _, m := range ms {
		if m.Name() == name {
			return m
		}
	}
	return nil
}

// fillCopy finds the first copy of the commands, else of the package of
// that name, and fills the live fields.
func (b *Bed) fillCopy(ctx context.Context, ms []*manager.Manager, row *Row, commands []string) {
	path := ""
	for _, c := range commands {
		if paths := b.env.FindAll(c, b.home.Bin()); len(paths) > 0 {
			path = paths[0]
			break
		}
	}
	if path == "" {
		path = b.copyByPackage(ctx, ms, row.Name)
	}
	if path == "" {
		if target := b.miseLink(commands); target != "" {
			e, _ := b.lock.Entry(row.Name)
			row.Path, row.Version, row.InstalledBy, row.Status = target, e.Version, "mise", StatusPresent
			return
		}
		row.Status = StatusMissing
		if row.Source == "" {
			row.Status = StatusNoSource
		}
		return
	}
	pk, err := b.owner(ctx, ms, path)
	if err != nil {
		row.Notes = append(row.Notes, err.Error())
	}
	row.Path, row.Version, row.InstalledBy, row.Status = path, pk.Version, pk.Manager, StatusPresent
	if row.Source == "" {
		row.Notes = append(row.Notes, "no source for other machines")
	}
}

// miseLink gives the target of a link in <home>/bin into the mise data
// folder: a tool that Sync installed.
func (b *Bed) miseLink(commands []string) string {
	data := b.miseData()
	bin := NewBin(b.home.Bin(), b.self)
	for _, c := range commands {
		t, ok := bin.target(c)
		if ok && data != "" && b.under(t, data) && fileExists(t) {
			return t
		}
	}
	return ""
}

// pickCopy asks which copy to lock when two managers or two versions give
// the tool. Empty is the first copy on PATH.
func (b *Bed) pickCopy(ctx context.Context, name string) (string, error) {
	w, err := b.Which(ctx, name)
	if err != nil || !twoCopies(w.Copies) {
		return "", err
	}
	q := Question{Kind: AskPickCopy, Subject: name, Text: fmt.Sprintf(
		"two copies of %s: %s and %s. Lock the first on PATH?",
		name, b.copyName(w.Copies[0]), b.copyName(w.Copies[1]))}
	ok, err := b.confirm(ctx, q)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("two copies of %s: nothing changed; put the copy that you want first on PATH", name)
	}
	return w.Copies[0].Path, nil
}

// copyName names one copy for a question.
func (b *Bed) copyName(c manager.Package) string {
	if c.Manager == "" {
		return "no manager"
	}
	return b.ManagerLabel(c.Manager) + " " + c.Name
}

// twoCopies is true when the copies come from two managers or have two
// versions.
func twoCopies(cs []manager.Package) bool {
	for _, c := range cs[min(1, len(cs)):] {
		if c.Manager != cs[0].Manager || c.Version != cs[0].Version {
			return true
		}
	}
	return false
}

// lockCopy writes the lock entry of a copy on this machine. It gives false
// when there is no copy.
func (b *Bed) lockCopy(ctx context.Context, name string, o AddOptions, ch *Change) (bool, error) {
	ms, err := b.managers(ctx)
	if err != nil {
		return false, err
	}
	path := cmp.Or(o.Copy, b.findCopy(ctx, ms, name))
	if path == "" {
		ch.Notes = append(ch.Notes, fmt.Sprintf("%s: run `%s sync`", noCopyNote, b.name))
		return false, nil
	}
	pk, err := b.owner(ctx, ms, path)
	if err != nil {
		return true, err
	}
	if pk.Version == "" {
		ch.Notes = append(ch.Notes, fmt.Sprintf("no version found for %s: the lock has no entry", path))
		return true, nil
	}
	e := b.entryOf(ctx, ms, pk, path, o.From)
	old, had := b.lock.Entry(name)
	if had {
		e.Source = cmp.Or(e.Source, old.Source)
		e.System = old.System
		if old.Version == e.Version {
			e.Assets = old.Assets
		}
	}
	if had && old.Version == e.Version && old.Source == e.Source && slices.Equal(old.Bins, e.Bins) {
		return true, nil
	}
	b.lock.Set(name, e)
	ch.Lock = append(ch.Lock, LockChange{Tool: name, From: old.Version, To: e.Version, Manager: pk.Manager,
		Source: e.Source, Platforms: len(e.Assets)})
	return true, nil
}

// findCopy gives the first copy of the tool on PATH: by its name, by the
// commands of its lock entry, else through a package of that name.
func (b *Bed) findCopy(ctx context.Context, ms []*manager.Manager, name string) string {
	old, _ := b.lock.Entry(name)
	for _, c := range append([]string{name}, old.Bins...) {
		if paths := b.env.FindAll(c, b.home.Bin()); len(paths) > 0 {
			return paths[0]
		}
	}
	return b.copyByPackage(ctx, ms, name)
}

// entryOf makes the lock entry of a copy: the version, the commands and the
// source that its manager gives, else from.
func (b *Bed) entryOf(ctx context.Context, ms []*manager.Manager, pk manager.Package, path string, from Source) LockEntry {
	e := LockEntry{Version: pk.Version, Source: from, Bins: []string{commandName(path)}}
	m := b.managerOf(ms, pk.Manager)
	if m == nil {
		return e
	}
	if bins, err := m.Bins(ctx, pk); err == nil && len(bins) > 0 {
		e.Bins = bins
	}
	if s, ok := m.Source(pk); ok {
		if src, err := ParseSource(s); err == nil {
			e.Source = src
		}
	}
	return e
}

// copyByPackage finds a copy through a package of that name, for a tool
// whose commands have other names (imagemagick gives magick).
func (b *Bed) copyByPackage(ctx context.Context, ms []*manager.Manager, name string) string {
	for _, m := range ms {
		pkgs, err := m.List(ctx)
		if err != nil {
			b.log.Debug("list", "manager", m.Name(), "err", err)
			continue
		}
		for _, pk := range pkgs {
			if pk.Name != name {
				continue
			}
			bins, _ := m.Bins(ctx, pk) // no commands is no copy
			for _, c := range bins {
				if paths := b.env.FindAll(c, b.home.Bin()); len(paths) > 0 {
					return paths[0]
				}
			}
		}
	}
	return ""
}

// change runs one read-change-write of the target file and the lock under
// the write lock. The files are read again under the lock, so a second
// writer loses nothing. repoRoot names another repository for projectFile.
func (b *Bed) change(ctx context.Context, projectFile bool, repoRoot string, dry bool, fn func(f editable) error) error {
	if !dry {
		unlock, err := b.beginWrite(ctx)
		if err != nil {
			return err
		}
		defer unlock()
	}
	f, err := b.target(projectFile, repoRoot)
	if err != nil {
		return err
	}
	if err := fn(f); err != nil {
		return err
	}
	if dry {
		return nil
	}
	if err := f.Save(); err != nil {
		return err
	}
	return b.lock.Save()
}

func (b *Bed) reload() error {
	cfg, err := LoadConfig(b.cfg.Path())
	if err != nil {
		return err
	}
	lock, err := LoadLock(b.lock.Path())
	if err != nil {
		return err
	}
	lock.build = b.build
	b.cfg, b.lock, b.repo = cfg, lock, nil
	if b.repoPath != "" && exists(b.repoPath) {
		if b.repo, err = LoadRepoFile(b.repoPath); err != nil {
			return err
		}
	}
	return nil
}

// target is the file that a change edits.
func (b *Bed) target(projectFile bool, repoRoot string) (editable, error) {
	if !projectFile {
		return b.cfg, nil
	}
	if repoRoot != "" {
		return LoadRepoFile(filepath.Join(repoRoot, RepoFileName))
	}
	if b.repoPath == "" {
		return nil, ErrNoRepository
	}
	if b.repo == nil {
		rf, err := LoadRepoFile(b.repoPath)
		if err != nil {
			return nil, err
		}
		b.repo = rf
	}
	return b.repo, nil
}

// notHere is the error of a remove from a layer that does not name the tool.
func (b *Bed) notHere(name string, projectFile bool) error {
	d, ok := Merge(b.allLayers()...).Lookup(name)
	switch {
	case !ok:
		return fmt.Errorf("%w: %s is not declared", ErrNotFound, name)
	case projectFile && slices.Contains(d.Layers, LayerYours):
		return fmt.Errorf("%w: %s is in toolbed.yaml; run without --project-file", ErrNotFound, name)
	case !projectFile && slices.Contains(d.Layers, LayerRepo):
		return fmt.Errorf("%w: %s is in the repository file; use --project-file", ErrNotFound, name)
	case slices.Contains(d.Layers, LayerInclude):
		label := Merge(b.allLayers()...).Label(LayerInclude)
		for _, l := range b.allLayers() {
			if _, ok := l.Tools[name]; ok && l.Name == LayerInclude {
				label = l.Label
				break
			}
		}
		return fmt.Errorf("%w: %s is in the include %s, which this command does not change", ErrNotFound, name, label)
	}
	return fmt.Errorf("%w: %s is in the %s layer, which this command does not change", ErrNotFound, name,
		Merge(b.allLayers()...).Label(d.Layer))
}

// autoInstall is auto_install of the config. The default is true.
func (b *Bed) autoInstall() bool { return b.cfg.AutoInstall == nil || *b.cfg.AutoInstall }

func (b *Bed) writable() error {
	if b.readOnly {
		return ErrReadOnly
	}
	return nil
}

// declaring gives the tool of a command: by the tool name, else by the
// commands of the config entry or of the lock entry.
func (b *Bed) declaring(command string) (Declared, bool) {
	set := b.Set()
	if d, ok := set.Lookup(command); ok && d.Spec.HasCommands(d.Name) {
		return d, true
	}
	for _, d := range set.Tools() {
		if !d.Spec.HasCommands(d.Name) {
			continue
		}
		if slices.Contains(b.commands(d), command) {
			return d, true
		}
	}
	return Declared{}, false
}

// commands gives the commands of a tool: the bins of the config, else the
// name and the bins of the lock.
func (b *Bed) commands(d Declared) []string {
	if len(d.Spec.Bins) > 0 {
		return d.Spec.Bins
	}
	out := []string{d.Name}
	if e, ok := b.lock.Entry(d.Name); ok {
		for _, c := range e.Bins {
			if !slices.Contains(out, c) {
				out = append(out, c)
			}
		}
	}
	return out
}

// source gives the source of the lock, else from: of the config.
func (b *Bed) source(d Declared) Source {
	if e, ok := b.lock.Entry(d.Name); ok && e.Source != "" {
		return e.Source
	}
	return d.Spec.From
}

// tilde writes a path under the user home with ~.
func (b *Bed) tilde(p string) string {
	if h := b.env.Home; h != "" {
		if rel, err := filepath.Rel(h, p); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return filepath.Join("~", rel)
		}
	}
	return p
}

// commandName is the file name of a command with no .exe, .cmd or .bat.
func commandName(path string) string {
	base := filepath.Base(path)
	switch strings.ToLower(filepath.Ext(base)) {
	case ".exe", ".cmd", ".bat":
		return base[:len(base)-4]
	}
	return base
}

func exists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

// editRemove changes the file and the lock for Remove.
func (b *Bed) editRemove(f editable, name string, o RemoveOptions, oldEntry LockEntry, hadEntry bool, ch *Change) error {
	hint := b.notHere(name, o.ProjectFile)
	ch.File = f.Path()
	ch.Before, _ = f.Bytes() // Bytes never fails
	changed, err := b.removePart(f, name, o)
	if err != nil {
		return err
	}
	ch.Changed = changed
	if !changed {
		return hint
	}
	ch.After, _ = f.Bytes() // Bytes never fails
	if o.MCP {
		clearLockMCP(b.lock, name, oldEntry, hadEntry)
		return nil
	}
	if o.Skills {
		clearLockSkills(b.lock, name, oldEntry, hadEntry)
		return nil
	}
	b.dropLockIfUnused(name, ch)
	return nil
}

func (b *Bed) removePart(f editable, name string, o RemoveOptions) (bool, error) {
	if o.MCP {
		if _, ok := f.(*RepoFile); ok {
			return false, fmt.Errorf("%w: the mcp part is only in %s", ErrInvalid, filepath.Base(b.cfg.Path()))
		}
		return b.cfg.RemoveMCP(name)
	}
	if o.Skills {
		if rf, ok := f.(*RepoFile); ok {
			return rf.RemoveSkill(name)
		}
		return b.cfg.RemoveSkill(name)
	}
	if o.ProjectFile {
		return b.repo.Remove(name)
	}
	return b.cfg.Remove(name)
}

func clearLockSkills(lock *Lock, name string, oldEntry LockEntry, hadEntry bool) {
	if !hadEntry || len(oldEntry.Skills) == 0 {
		return
	}
	e := oldEntry
	e.Skills = nil
	lock.Set(name, e)
}

func clearLockMCP(lock *Lock, name string, oldEntry LockEntry, hadEntry bool) {
	if !hadEntry || oldEntry.MCP == nil {
		return
	}
	e := oldEntry
	e.MCP = nil
	if e.Version == "" && len(e.Skills) == 0 {
		lock.Delete(name)
		return
	}
	lock.Set(name, e)
}

func (b *Bed) dropLockIfUnused(name string, ch *Change) {
	if _, still := Merge(b.allLayers()...).Lookup(name); still {
		return
	}
	if e, ok := b.lock.Entry(name); ok {
		b.lock.Delete(name)
		ch.Lock = append(ch.Lock, LockChange{Tool: name, From: e.Version})
	}
}

// removeStoredSkills removes the store copies when the tool leaves the
// layers or loses its skill part.
func (b *Bed) removeStoredSkills(name string, d Declared, oldEntry LockEntry, skillsOnly bool) error {
	if skillsOnly {
		return b.removeToolSkills(name, d, oldEntry, true)
	}
	if _, still := b.lock.Entry(name); still {
		return nil
	}
	return b.removeToolSkills(name, d, oldEntry, false)
}

// openPlaced opens the record under the write lock. With dry true the save
// func only releases the lock. It gives a save func that saves and releases.
func (b *Bed) openPlaced(ctx context.Context, dry bool) (*harness.Placed, func() error, error) {
	l, err := filelock.Acquire(ctx, filepath.Join(b.home.Cache(), "write.lock"))
	if err != nil {
		return nil, nil, err
	}
	p, err := harness.LoadPlaced(b.home.Placed())
	if err != nil {
		_ = l.Release() // the load error wins
		return nil, nil, err
	}
	if dry {
		return p, func() error {
			_ = l.Release() // a dry run changes nothing
			return nil
		}, nil
	}
	return p, func() error {
		saveErr := p.Save()
		_ = l.Release() // nothing to report after the save
		return saveErr
	}, nil
}

// removeToolSkills moves an own skill copy to the backups, or deletes the
// store copy of a source. With skillsOnly it does this for the skills part
// of a tool that still has commands.
func (b *Bed) removeToolSkills(name string, d Declared, e LockEntry, skillsOnly bool) error {
	store := b.SkillStore()
	names := slices.Sorted(maps.Keys(e.Skills))
	if len(names) == 0 && d.Spec.Skills != nil && d.Spec.Skills.Kind() == SkillOwn {
		names = []string{name}
	}
	own := d.Spec.Skills != nil && d.Spec.Skills.Kind() == SkillOwn
	for _, n := range names {
		if !store.Has(n) {
			continue
		}
		if own {
			dest := filepath.Join(b.home.Backups(), time.Now().Format(fileedit.BackupStamp), "skills", name)
			if _, err := os.Lstat(dest); err == nil {
				dest = filepath.Join(dest, n)
			}
			if err := store.Remove(n, dest); err != nil {
				return err
			}
			continue
		}
		if err := store.Remove(n, ""); err != nil {
			return err
		}
	}
	return nil
}

func (b *Bed) listRow(ctx context.Context, d Declared, ms []*manager.Manager, st *machineState,
	pins map[string]folderPin, placedTools map[string]bool) Row {
	row := Row{Name: d.Name, Layer: d.Layer, Layers: d.Layers, State: d.Spec.State, Source: b.source(d)}
	if d.Spec.MCP != nil {
		row.MCP = b.mcpServer(d).Kind
	}
	b.fillListStatus(ctx, d, &row, ms, st, pins, placedTools)
	if e, ok := b.lock.Entry(d.Name); ok && e.emulated(b.platform) {
		row.Notes = append(row.Notes, NoteEmulated)
	}
	return row
}

func (b *Bed) fillListStatus(ctx context.Context, d Declared, row *Row, ms []*manager.Manager,
	st *machineState, pins map[string]folderPin, placedTools map[string]bool) {
	if !d.Spec.HasCommands(d.Name) {
		row.Status = StatusMissing
		if d.Spec.MCP != nil && placedTools[d.Name] {
			row.Status = StatusPresent
		}
		return
	}
	b.fillCopy(ctx, ms, row, b.commands(d))
	b.markMismatch(row, st, pins)
}

// probeSkillHashes hashes the skills that a setup probe wrote.
func probeSkillHashes(dir string, skills []string) map[string]string {
	out := map[string]string{}
	for _, name := range skills {
		if hash, err := SkillHash(os.DirFS(filepath.Join(dir, name))); err == nil {
			out[name] = hash
		}
	}
	return out
}
