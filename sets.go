package toolbed

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/trebi-ai/agent-toolbed/internal/fileedit"
	"github.com/trebi-ai/agent-toolbed/setpack"
)

// maxSetBytes bounds a set file and its download.
const maxSetBytes int64 = 64 << 20

// setFetchTimeout bounds the download of a set.
const setFetchTimeout = 60 * time.Second

// AddSetOptions configures AddSet. Into is the config file that gets the
// include (empty is yours; a product gives the file of an agent). Origin
// is the text of the report ("a file", the URL).
type AddSetOptions struct {
	Into    string
	Name    string
	Origin  string
	Replace bool
	NoSync  bool
	DryRun  bool
}

// SetPlan is what a set adds, before the question. It is the JSON of
// add --dry-run --json.
type SetPlan struct {
	Name     string          `json:"name"`
	Origin   string          `json:"origin"`
	SHA256   string          `json:"sha256"`
	Tools    []SetTool       `json:"tools"`
	Skills   []ExportedSkill `json:"skills,omitempty"`
	MCP      []string        `json:"mcp,omitempty"`
	Logins   []string        `json:"logins,omitempty"`
	Replaces bool            `json:"replaces,omitempty"`
}

// SetTool is one tool of a set and what the receiver does for it.
type SetTool struct {
	Name    string `json:"name"`
	Have    bool   `json:"have"`
	Version string `json:"version,omitempty"`
	Source  Source `json:"source,omitempty"`
	Action  Action `json:"action,omitempty"`
}

// AddSetReport is what AddSet gives.
type AddSetReport struct {
	Plan   SetPlan     `json:"plan"`
	Change Change      `json:"change"`
	Lock   LockMerge   `json:"lock"`
	Sync   *SyncReport `json:"sync,omitempty"`
}

// RemoveSetOptions configures RemoveSet. From is the config file that
// loses the include (empty is yours).
type RemoveSetOptions struct {
	From   string
	DryRun bool
}

// FetchSet opens a local set file, or downloads an https address. It gives
// the origin text of the report. An http address needs a loopback host.
func (b *Bed) FetchSet(ctx context.Context, src string) (io.ReadCloser, string, error) {
	if strings.Contains(src, "://") {
		u, err := url.Parse(src)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") {
			return nil, "", fmt.Errorf("%w: set address %q: use https", ErrInvalid, src)
		}
		if u.Scheme == "http" && !loopbackHost(u.Hostname()) {
			return nil, "", fmt.Errorf("%w: set address %q: http needs a loopback host; use https", ErrInvalid, src)
		}
		rc, err := b.fetchSetURL(ctx, src)
		if err != nil {
			return nil, src, err
		}
		return rc, src, nil
	}
	f, err := os.Open(src)
	if err != nil {
		return nil, "a file", fmt.Errorf("open set %s: %w", src, err)
	}
	return f, "a file", nil
}

func (b *Bed) fetchSetURL(ctx context.Context, src string) (io.ReadCloser, error) {
	cctx, cancel := context.WithTimeout(ctx, setFetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, src, nil)
	if err != nil {
		return nil, fmt.Errorf("GET %s: %w", src, err)
	}
	req.Header.Set("User-Agent", "toolbed")
	client := b.http
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("GET %s: %w", src, err)
	}
	defer resp.Body.Close() //nolint:errcheck // read only
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: %s", src, resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxSetBytes+1))
	if err != nil {
		return nil, fmt.Errorf("GET %s: %w", src, err)
	}
	if int64(len(data)) > maxSetBytes {
		return nil, setpack.ErrTooLarge
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

type openedSet struct {
	archive *setpack.Archive
	name    string
	cfg     *Config
	dir     string
	same    bool
	exists  bool
}

// AddSet checks a set, shows its plan, asks one time, unpacks it into the
// sets folder of the home, adds one include line, merges the lock, and
// runs a sync.
func (b *Bed) AddSet(ctx context.Context, r io.Reader, o AddSetOptions) (AddSetReport, error) { //nolint:gocyclo // one branch per set step
	var rep AddSetReport
	dry := o.DryRun || b.dryRun
	opened, plan, err := b.openSetPlan(ctx, r, o, dry)
	if err != nil {
		return rep, err
	}
	rep.Plan = plan
	if dry {
		ch, err := b.setIncludeChange(opened.name, o.Into)
		rep.Change = ch
		return rep, err
	}
	ok, err := b.confirm(ctx, Question{Kind: AskAllowSet, Subject: opened.name,
		Text: "allow this set?", Detail: setPlanLines(plan)})
	if err != nil || !ok {
		return rep, err
	}
	if ok, err := b.confirmSetReplace(ctx, opened, o.Replace); err != nil || !ok {
		return rep, err
	}
	if !opened.exists || !opened.same {
		if err := opened.archive.Unpack(opened.dir); err != nil {
			return rep, err
		}
	}
	ch, lm, err := b.applySetIncludeLock(ctx, opened.name, o.Into, opened.archive.Lock)
	if err != nil {
		return rep, err
	}
	rep.Change, rep.Lock = ch, lm
	if !opened.same && !o.NoSync {
		if err := b.syncAddedSet(ctx, opened, o, ch, &rep); err != nil {
			return rep, err
		}
	}
	if !opened.same || ch.Changed || len(lm.Added) > 0 {
		b.emit(Event{Kind: EventSetAdd, Command: "add",
			Text: fmt.Sprintf("set %s: %d tools", opened.name, len(plan.Tools))})
	}
	return rep, nil
}

func (b *Bed) openSetPlan(ctx context.Context, r io.Reader, o AddSetOptions, dry bool) (*openedSet, SetPlan, error) {
	var zero SetPlan
	if o.Name != "" && !setName.MatchString(o.Name) {
		return nil, zero, fmt.Errorf("%w: set name %q: use lowercase letters, digits and -", ErrInvalid, o.Name)
	}
	if !dry {
		if err := b.writable(); err != nil {
			return nil, zero, err
		}
	}
	h := sha256.New()
	a, err := setpack.Open(io.TeeReader(r, h), 0)
	if err != nil {
		return nil, zero, err
	}
	name := cmp.Or(o.Name, a.Manifest.Name)
	if !setName.MatchString(name) {
		return nil, zero, fmt.Errorf("%w: set name %q: use lowercase letters, digits and -", ErrInvalid, name)
	}
	cfg, err := loadConfigData(a.Config, "the set config")
	if err != nil {
		return nil, zero, err
	}
	lock, err := decodeSetLock(a.Lock)
	if err != nil {
		return nil, zero, err
	}
	dir := b.home.SetDir(name)
	same, exists, err := setDirMatches(dir, a)
	if err != nil {
		return nil, zero, err
	}
	plan, err := b.buildSetPlan(ctx, cfg, lock, a, setPlanArgs{
		name: name, origin: o.Origin, sha: "sha256:" + hex.EncodeToString(h.Sum(nil)),
		replaces: exists && !same,
	})
	if err != nil {
		return nil, zero, err
	}
	return &openedSet{archive: a, name: name, cfg: cfg, dir: dir, same: same, exists: exists}, plan, nil
}

func (b *Bed) confirmSetReplace(ctx context.Context, opened *openedSet, replace bool) (bool, error) {
	if !opened.exists || opened.same {
		return true, nil
	}
	if !replace {
		ok, err := b.confirm(ctx, Question{Kind: AskReplaceSet, Subject: opened.name,
			Text: fmt.Sprintf("replace the set %s?", opened.name)})
		if err != nil || !ok {
			return ok, err
		}
	}
	if err := b.backupSetDir(opened.name, opened.dir); err != nil {
		return false, err
	}
	return true, nil
}

func (b *Bed) syncAddedSet(ctx context.Context, opened *openedSet, o AddSetOptions, ch Change, rep *AddSetReport) error {
	names := slices.Sorted(maps.Keys(opened.cfg.Tools))
	var srep SyncReport
	var err error
	if o.Into == "" || ch.File == b.cfg.Path() {
		if err := b.reload(); err != nil {
			return err
		}
		if err := b.reloadIncludes(); err != nil {
			return err
		}
		srep, err = b.Sync(ctx, SyncOptions{Tools: names})
	} else {
		srep, err = b.syncSetInto(ctx, ch.File, names)
	}
	rep.Sync = &srep
	return err
}

// RemoveSet removes set:<name> from the config of the user or of From. It
// removes the lock entries of tools that no layer names now, moves the
// set folder to a backup, and places the skills again. It never uninstalls
// a copy and never deletes a login.
func (b *Bed) RemoveSet(ctx context.Context, name string, o RemoveSetOptions) (Change, error) {
	if !setName.MatchString(name) {
		return Change{}, fmt.Errorf("%w: set name %q: use lowercase letters, digits and -", ErrInvalid, name)
	}
	dry := o.DryRun || b.dryRun
	if !dry {
		if err := b.writable(); err != nil {
			return Change{}, err
		}
	}
	fromPath := b.cfg.Path()
	if o.From != "" {
		p, err := b.configPath(o.From)
		if err != nil {
			return Change{}, err
		}
		fromPath = p
	}
	include := Include("set:" + name)
	if dry {
		return b.dryRemoveSet(fromPath, include, name)
	}
	candidates := setConfigTools(b.home.SetDir(name))
	var ch Change
	err := func() error {
		unlock, err := b.beginWrite(ctx)
		if err != nil {
			return err
		}
		defer unlock()
		ch, err = b.editRemoveSet(include, name, fromPath, candidates)
		return err
	}()
	if err != nil {
		return ch, err
	}
	if err := b.reload(); err != nil {
		return ch, err
	}
	if err := b.reloadIncludes(); err != nil {
		return ch, err
	}
	binRep, err := b.Reconcile(ctx)
	ch.Bin = &binRep
	if err != nil {
		return ch, err
	}
	var srep SyncReport
	if err := b.placeSkills(ctx, b.Set(), SyncOptions{}, &srep); err != nil {
		return ch, err
	}
	b.emit(Event{Kind: EventSetRemove, Command: "remove", Text: "set " + name})
	return ch, nil
}

func (b *Bed) editRemoveSet(include Include, name, fromPath string, candidates []string) (Change, error) { //nolint:gocyclo // one branch per remove step
	var ch Change
	c, err := LoadConfig(fromPath)
	if err != nil {
		return ch, err
	}
	ch.File = fromPath
	ch.Before, _ = c.Bytes() // Bytes never fails
	changed, err := c.RemoveInclude(include)
	if err != nil {
		return ch, err
	}
	if !changed {
		return ch, fmt.Errorf("%w: include set:%s in %s", ErrNotFound, name, filepath.Base(fromPath))
	}
	ch.Changed = true
	ch.After, _ = c.Bytes() // Bytes never fails
	if err := c.Save(); err != nil {
		return ch, err
	}
	if err := b.reload(); err != nil {
		return ch, err
	}
	if fromPath == b.cfg.Path() {
		if err := b.reloadIncludes(); err != nil {
			return ch, err
		}
	}
	layerSet := b.Set()
	if fromPath != b.cfg.Path() {
		if layers, _, err := b.fromLayers(fromPath, "", map[string]bool{}); err == nil {
			layerSet = Merge(append(slices.Clone(layerSet.Layers()), layers...)...)
		}
	}
	if len(candidates) == 0 {
		candidates = slices.Sorted(maps.Keys(b.lock.Tools))
	}
	for _, n := range candidates {
		if _, still := layerSet.Lookup(n); still {
			continue
		}
		if e, ok := b.lock.Entry(n); ok {
			b.lock.Delete(n)
			ch.Lock = append(ch.Lock, LockChange{Tool: n, From: e.Version})
		}
	}
	if len(ch.Lock) > 0 {
		if err := b.lock.Save(); err != nil {
			return ch, err
		}
	}
	if err := b.backupSetDir(name, b.home.SetDir(name)); err != nil {
		return ch, err
	}
	return ch, nil
}

func (b *Bed) dryRemoveSet(fromPath string, include Include, name string) (Change, error) {
	c, err := LoadConfig(fromPath)
	if err != nil {
		return Change{}, err
	}
	ch := Change{File: fromPath}
	ch.Before, _ = c.Bytes() // Bytes never fails
	changed, err := c.RemoveInclude(include)
	if err != nil {
		return ch, err
	}
	if !changed {
		return ch, fmt.Errorf("%w: include set:%s in %s", ErrNotFound, name, filepath.Base(fromPath))
	}
	ch.Changed = true
	ch.After, _ = c.Bytes() // Bytes never fails
	return ch, nil
}

func (b *Bed) applySetIncludeLock(ctx context.Context, name, into string, lockText []byte) (Change, LockMerge, error) {
	unlock, err := b.beginWrite(ctx)
	if err != nil {
		return Change{}, LockMerge{}, err
	}
	defer unlock()
	var ch Change
	path := b.cfg.Path()
	if into != "" {
		p, err := b.configPath(into)
		if err != nil {
			return ch, LockMerge{}, err
		}
		path = p
	}
	c := b.cfg
	if path != b.cfg.Path() {
		c, err = LoadConfig(path)
		if err != nil {
			return ch, LockMerge{}, err
		}
	}
	ch.File = path
	ch.Before, _ = c.Bytes() // Bytes never fails
	changed, err := c.AddInclude(Include("set:" + name))
	if err != nil {
		return ch, LockMerge{}, err
	}
	ch.Changed = changed
	ch.After, _ = c.Bytes() // Bytes never fails
	if changed {
		if err := c.Save(); err != nil {
			return ch, LockMerge{}, err
		}
	}
	lm, err := mergeSetLock(b.lock, lockText)
	if err != nil {
		return ch, lm, err
	}
	return ch, lm, nil
}

func (b *Bed) setIncludeChange(name, into string) (Change, error) {
	path := b.cfg.Path()
	if into != "" {
		p, err := b.configPath(into)
		if err != nil {
			return Change{}, err
		}
		path = p
	}
	c := b.cfg
	if path != b.cfg.Path() {
		var err error
		c, err = LoadConfig(path)
		if err != nil {
			return Change{}, err
		}
	}
	ch := Change{File: path}
	ch.Before, _ = c.Bytes() // Bytes never fails
	changed, err := c.AddInclude(Include("set:" + name))
	if err != nil {
		return ch, err
	}
	ch.Changed = changed
	ch.After, _ = c.Bytes() // Bytes never fails
	return ch, nil
}

// reloadIncludes reads the include layers of the current config again.
func (b *Bed) reloadIncludes() error {
	owner := Layer{Name: LayerYours, Label: filepath.Base(b.cfg.Path()), Path: absPath(b.cfg.Path()), Tools: b.cfg.layerTools()}
	b.yoursIncludes = nil
	b.badIncludes = nil
	b.includeErr = nil
	seen := map[string]bool{filepath.Clean(owner.Path): true}
	b.yoursIncludes = b.loadIncludes(owner, b.cfg, seen, 0)
	return b.includeErr
}

func (b *Bed) syncSetInto(ctx context.Context, cfgPath string, names []string) (SyncReport, error) {
	cfg, err := LoadConfig(cfgPath)
	if err != nil {
		return SyncReport{}, err
	}
	oldCfg, oldInc, oldBad, oldErr := b.cfg, b.yoursIncludes, b.badIncludes, b.includeErr
	b.cfg, b.yoursIncludes, b.badIncludes, b.includeErr = cfg, nil, nil, nil
	defer func() {
		b.cfg, b.yoursIncludes, b.badIncludes, b.includeErr = oldCfg, oldInc, oldBad, oldErr
	}()
	if err := b.reloadIncludes(); err != nil {
		return SyncReport{}, err
	}
	return b.Sync(ctx, SyncOptions{Tools: names})
}

func (b *Bed) configPath(p string) (string, error) {
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		return filepath.Join(b.env.Home, filepath.FromSlash(rest)), nil
	}
	if filepath.IsAbs(p) {
		return filepath.Clean(p), nil
	}
	if b.workDir != "" {
		return absPath(filepath.Join(b.workDir, p)), nil
	}
	return absPath(p), nil
}

func loadConfigData(data []byte, name string) (*Config, error) {
	f := &yamlFile{path: name}
	if err := f.parse(data); err != nil {
		return nil, err
	}
	c := &Config{file: f}
	if err := c.decode(); err != nil {
		return nil, err
	}
	return c, nil
}

func decodeSetLock(text []byte) (*Lock, error) {
	l := &Lock{Version: 1, Tools: map[string]LockEntry{}}
	if len(strings.TrimSpace(string(text))) == 0 {
		return l, nil
	}
	if err := l.decode(text, "the set lock"); err != nil {
		return nil, err
	}
	return l, nil
}

func mergeSetLock(lock *Lock, text []byte) (LockMerge, error) {
	var m LockMerge
	if len(strings.TrimSpace(string(text))) == 0 {
		return m, nil
	}
	other := &Lock{}
	if err := other.decode(text, "the set lock"); err != nil {
		return m, err
	}
	names := slices.Sorted(maps.Keys(other.Tools))
	for _, n := range names {
		e := other.Tools[n]
		here, ok := lock.Entry(n)
		switch {
		case !ok:
			lock.Set(n, e)
			m.Added = append(m.Added, LockChange{Tool: n, To: e.Version, Source: e.Source})
		case here.Version != e.Version:
			m.Differs = append(m.Differs, LockDiff{Tool: n, Here: here.Version, Other: e.Version})
		}
	}
	if len(m.Added) == 0 {
		return m, nil
	}
	return m, lock.Save()
}

type setPlanArgs struct {
	name     string
	origin   string
	sha      string
	replaces bool
}

func (b *Bed) buildSetPlan(ctx context.Context, cfg *Config, lock *Lock, a *setpack.Archive, args setPlanArgs) (SetPlan, error) { //nolint:gocyclo // one branch per tool part
	names := slices.Sorted(maps.Keys(cfg.Tools))
	plan := SetPlan{Name: args.name, Origin: args.origin, SHA256: args.sha, Tools: make([]SetTool, 0, len(names)), Replaces: args.replaces}
	rows := map[string]Row{}
	if len(names) > 0 {
		list, err := b.List(ctx, ListOptions{Tools: names})
		if err != nil {
			return plan, err
		}
		for _, row := range list {
			if row.Version != "" || row.Path != "" {
				rows[row.Name] = row
			}
		}
	}
	ms, err := b.managers(ctx)
	if err != nil {
		return plan, err
	}
	for _, name := range names {
		spec := cfg.Tools[name]
		e, locked := lock.Entry(name)
		source := e.Source
		if source == "" {
			source = spec.From
		}
		tool := SetTool{Name: name, Source: source}
		if row, ok := rows[name]; ok {
			tool.Have = true
			tool.Version = row.Version
		} else {
			tool.Version = e.Version
			if spec.HasCommands(name) {
				d := Declared{Name: name, Spec: spec, Layer: LayerInclude}
				step := b.step(ctx, ms, d, e, locked && e.Version != "")
				tool.Action = step.Action
				if tool.Version == "" {
					tool.Version = step.Version
				}
				if source == "" {
					source = step.Source
					tool.Source = source
				}
			}
		}
		plan.Tools = append(plan.Tools, tool)
		if spec.MCP != nil {
			plan.MCP = append(plan.MCP, name)
		}
		if needsLogin(spec) {
			plan.Logins = append(plan.Logins, name)
		}
		if spec.Skills != nil {
			plan.Skills = append(plan.Skills, setPlanSkill(name, spec.Skills, a))
		}
	}
	return plan, nil
}

func setPlanSkill(tool string, spec *SkillSpec, a *setpack.Archive) ExportedSkill {
	ex := ExportedSkill{Tool: tool, Name: tool}
	switch spec.Kind() {
	case SkillGitHub:
		ex.Travel = TravelGit
	case SkillCommand:
		ex.Travel = TravelCommand
	case SkillSet:
		skill := strings.TrimPrefix(string(spec.From), "set:")
		ex.Name = skill
		ex.Travel = TravelCopy
		files, _ := aSkillFiles(a, skill)
		ex.Copy = &setpack.SkillCopy{Name: skill, Files: files}
	default:
		ex.Travel = TravelCopy
	}
	return ex
}

func aSkillFiles(a *setpack.Archive, skill string) (int, int64) {
	if a == nil {
		return 0, 0
	}
	files := 0
	for name := range a.Manifest.Files {
		if strings.HasPrefix(name, setpack.SkillsDir+skill+"/") {
			files++
		}
	}
	return files, 0
}

func setPlanLines(plan SetPlan) []string {
	var lines []string
	lines = append(lines, fmt.Sprintf("set %s · %s · %s", plan.Name, plan.Origin, shortDigest(plan.SHA256)))
	var have []string
	for _, t := range plan.Tools {
		if t.Have {
			have = append(have, t.Name)
		}
	}
	if len(have) > 0 {
		lines = append(lines, "tools   "+strings.Join(have, ", ")+": you have them")
	}
	for _, t := range plan.Tools {
		if !t.Have {
			lines = append(lines, "tools   "+t.Name+setToolDetail(t))
		}
	}
	for _, s := range plan.Skills {
		lines = append(lines, "skills  "+s.Name+setSkillDetail(s))
	}
	if len(plan.MCP) > 0 {
		lines = append(lines, "mcp     "+strings.Join(plan.MCP, ", "))
	}
	if len(plan.Logins) > 0 {
		lines = append(lines, "logins  "+strings.Join(plan.Logins, ", "))
	}
	return lines
}

func setToolDetail(t SetTool) string {
	head := ""
	if t.Version != "" {
		head = " " + t.Version
	}
	switch t.Action {
	case ActionInstall:
		return head + ": " + t.Source.Backend() + ", installs"
	case ActionSystem, ActionNeedsRoot:
		return head + ": system, installs"
	case ActionNoSource:
		return ": no source"
	case ActionNone, "":
		return head
	}
	return head + ": " + string(t.Action)
}

func setSkillDetail(s ExportedSkill) string {
	switch s.Travel {
	case TravelCopy:
		if s.Copy != nil {
			return fmt.Sprintf(": in the set, %d files", s.Copy.Files)
		}
		return ": in the set"
	case TravelGit:
		return ": from git"
	case TravelCommand:
		return ": from the binary"
	case TravelLeft:
		return ": " + s.Note
	}
	return ": " + string(s.Travel)
}

func shortDigest(sum string) string {
	if i := strings.Index(sum, ":"); i >= 0 {
		sum = sum[i+1:]
	}
	if len(sum) > 12 {
		sum = sum[:12] + "…"
	}
	return sum
}

func setDirMatches(dir string, a *setpack.Archive) (same, exists bool, err error) { //nolint:gocyclo // one branch per file kind
	st, err := os.Stat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return false, false, nil
	}
	if err != nil {
		return false, false, fmt.Errorf("read %s: %w", dir, err)
	}
	if !st.IsDir() {
		return false, true, nil
	}
	if len(a.Manifest.Files) == 0 {
		cfg, err := os.ReadFile(filepath.Join(dir, setpack.ConfigName))
		if err != nil || string(cfg) != string(a.Config) {
			return false, true, nil
		}
		lock, err := os.ReadFile(filepath.Join(dir, setpack.LockName))
		return err == nil && string(lock) == string(a.Lock), true, nil
	}
	seen := 0
	ok := true
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == dir {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		relSlash := filepath.ToSlash(rel)
		want, listed := a.Manifest.Files[relSlash]
		if !listed {
			ok = false
			return filepath.SkipAll
		}
		fi, err := os.Lstat(p)
		if err != nil {
			return err
		}
		var data []byte
		switch {
		case fi.Mode()&os.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			data = []byte(target)
		case fi.Mode().IsRegular():
			if data, err = os.ReadFile(p); err != nil {
				return err
			}
		default:
			ok = false
			return filepath.SkipAll
		}
		if hashSetData(data) != want {
			ok = false
			return filepath.SkipAll
		}
		seen++
		return nil
	})
	if err != nil {
		return false, true, err
	}
	return ok && seen == len(a.Manifest.Files), true, nil
}

func hashSetData(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func setConfigTools(dir string) []string {
	c, err := LoadConfig(filepath.Join(dir, setpack.ConfigName))
	if err != nil {
		return nil
	}
	return slices.Sorted(maps.Keys(c.Tools))
}

func (b *Bed) backupSetDir(name, dir string) error {
	if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return fmt.Errorf("stat %s: %w", dir, err)
	}
	base := filepath.Join(b.home.Backups(), time.Now().Format(fileedit.BackupStamp), "sets", name)
	dst := base
	for i := 1; ; i++ {
		if _, err := os.Lstat(dst); errors.Is(err, fs.ErrNotExist) {
			break
		} else if err != nil {
			return fmt.Errorf("backup %s: %w", dst, err)
		}
		dst = fmt.Sprintf("%s.%d", base, i)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return fmt.Errorf("backup %s: %w", dir, err)
	}
	if err := os.Rename(dir, dst); err != nil {
		return fmt.Errorf("backup %s: %w", dir, err)
	}
	return nil
}
