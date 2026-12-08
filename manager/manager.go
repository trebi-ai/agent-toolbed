package manager

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/trebi-ai/agent-toolbed/internal/shimfile"
)

// Package is one package that a manager installed. Path is the install
// path, when the manager gives one. Source is an exact source that a probe
// found. Bins are the commands, when the list gives them.
type Package struct {
	Manager string   `json:"manager"`
	Name    string   `json:"name"`
	Version string   `json:"version,omitempty"`
	Path    string   `json:"path,omitempty"`
	Source  string   `json:"source,omitempty"`
	Bins    []string `json:"bins,omitempty"`
	URLs    []string `json:"urls,omitempty"`
}

// Manager is a manager that is present on this machine.
type Manager struct {
	file    File
	vars    map[string]string
	env     Env
	owners  []*regexp.Regexp
	listed  []Package
	listErr error
	once    sync.Once
}

const (
	listTimeout    = 20 * time.Second
	ownerTimeout   = 5 * time.Second
	installTimeout = 30 * time.Minute
)

// ErrNeedsRoot means that the install command of a manager needs root. The
// package never runs sudo.
var ErrNeedsRoot = errors.New("manager: the install needs root")

func (m *Manager) Name() string { return m.file.Name }
func (m *Manager) File() File   { return m.file }

// Search finds the package name that this manager can install. It gives no
// package when the manager does not have it. The caller sets the timeout
// with ctx.
func (m *Manager) Search(ctx context.Context, name string) ([]Package, error) {
	s := m.file.Search
	if s.Cmd == "" {
		return nil, nil
	}
	argv, err := template(s.Cmd).argv(m.values(name, "", ""))
	if err != nil {
		return nil, err
	}
	out, err := m.env.run(ctx, listTimeout, argv)
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("search %s: %w", m.file.Name, ctx.Err())
		}
		return nil, nil // most managers exit 1 for an unknown name
	}
	return s.Parse.searchPackages(out, m.file.Name, name)
}

// Install runs the install command for one package. It refuses a manager
// that needs root: the caller prints the command instead.
func (m *Manager) Install(ctx context.Context, name, version string) error {
	if m.file.NeedsRoot {
		return fmt.Errorf("%w: %s", ErrNeedsRoot, m.file.Name)
	}
	argv, err := m.Argv("install", name, version)
	if err != nil {
		return err
	}
	if _, err := m.env.run(ctx, installTimeout, argv); err != nil {
		return fmt.Errorf("install %s: %w", name, err)
	}
	return nil
}

// List gives the installed packages. It runs the list command once.
func (m *Manager) List(ctx context.Context) ([]Package, error) {
	m.once.Do(func() { m.listed, m.listErr = m.list(ctx) })
	return m.listed, m.listErr
}

// Owner gives the package of one path through this manager. The version
// comes from the path template, else from List, else from the probe.
func (m *Manager) Owner(ctx context.Context, path string) (Package, bool, error) {
	steps := linkChain(path)
	for i := len(steps) - 1; i >= 0; i-- {
		if pk, ok := m.matchPath(ctx, path, steps[i]); ok {
			return pk, true, nil
		}
	}
	if m.file.Owner.Cmd == "" {
		return Package{}, false, nil
	}
	return m.ownerCmd(ctx, path, steps[len(steps)-1])
}

// Bins gives the commands that the package gives.
func (m *Manager) Bins(ctx context.Context, p Package) ([]string, error) {
	if len(p.Bins) > 0 {
		return p.Bins, nil
	}
	b := m.file.Bins
	vals := m.values(p.Name, p.Version, "")
	filter := ""
	if b.Filter != "" {
		f, err := template(b.Filter).expand(vals)
		if err != nil {
			return nil, err
		}
		filter = f
	}
	switch {
	case b.Path != "":
		return m.globBins(vals, filter)
	case b.Cmd != "":
		return m.cmdBins(ctx, vals, filter)
	}
	return nil, nil
}

// Source gives the exact source of the package. ok is false when the file
// has no source template and no probe found one.
func (m *Manager) Source(p Package) (string, bool) {
	if p.Source != "" {
		return p.Source, true
	}
	if m.file.Source == "" {
		return "", false
	}
	s, err := template(m.file.Source).expand(m.values(p.Name, p.Version, ""))
	if err != nil {
		return "", false
	}
	return s, true
}

// Argv gives the command of an action (install, upgrade or uninstall) with
// the placeholders filled.
func (m *Manager) Argv(action string, name, version string) ([]string, error) {
	var t string
	switch action {
	case "install":
		t = m.file.Install
	case "upgrade":
		t = m.file.Upgrade
	case "uninstall":
		t = m.file.Uninstall
	default:
		return nil, fmt.Errorf("%w: action %q", ErrInvalid, action)
	}
	if t == "" {
		return nil, fmt.Errorf("%w: %s has no %s command", ErrInvalid, m.file.Name, action)
	}
	return template(t).argv(m.values(name, version, ""))
}

// globBins gives the files of the bins.path glob that can run and whose
// real path holds filter.
func (m *Manager) globBins(vals map[string]string, filter string) ([]string, error) {
	glob, err := template(m.file.Bins.Path).expand(vals)
	if err != nil {
		return nil, err
	}
	files, err := filepath.Glob(glob)
	if err != nil {
		return nil, fmt.Errorf("%w: bins.path %q: %w", ErrInvalid, m.file.Bins.Path, err)
	}
	var out []string
	for _, f := range files {
		real, err := filepath.EvalSymlinks(f)
		if err == nil && strings.Contains(toSlash(real), filter) && executable(f) {
			out = append(out, filepath.Base(f))
		}
	}
	return out, nil
}

// cmdBins gives the file names of the lines of bins.cmd that hold filter.
func (m *Manager) cmdBins(ctx context.Context, vals map[string]string, filter string) ([]string, error) {
	argv, err := template(m.file.Bins.Cmd).argv(vals)
	if err != nil {
		return nil, err
	}
	out, err := m.env.run(ctx, listTimeout, argv)
	if err != nil {
		return nil, err
	}
	var bins []string
	for _, l := range strings.Split(string(out), "\n") {
		l = strings.TrimSpace(l)
		if l != "" && strings.Contains(l, filter) && !slices.Contains(bins, filepath.Base(l)) {
			bins = append(bins, filepath.Base(l))
		}
	}
	return bins, nil
}

func (m *Manager) list(ctx context.Context) ([]Package, error) {
	l := m.file.List
	switch {
	case l.Dirs != "" && l.Parse.Format == FormatScoopApps:
		return m.listApps()
	case l.Dirs != "":
		return m.listDirs()
	case l.Cmd != "":
		return m.listCmd(ctx)
	}
	return nil, nil
}

// listApps reads a scoop apps folder: <dir>/<name>/<version>.
func (m *Manager) listApps() ([]Package, error) {
	dir, err := template(m.file.List.Dirs).expand(m.vars)
	if err != nil {
		return nil, err
	}
	pkgs, err := withManager(parseScoopApps(os.DirFS(dir)))(m.file.Name)
	if err != nil {
		return nil, err
	}
	for i, pk := range pkgs {
		pkgs[i].Path = filepath.Join(dir, pk.Name, pk.Version)
	}
	return pkgs, nil
}

// listDirs matches the folders of a glob with the pattern.
func (m *Manager) listDirs() ([]Package, error) {
	l := m.file.List
	glob, err := template(l.Dirs).expand(m.vars)
	if err != nil {
		return nil, err
	}
	files, err := filepath.Glob(glob)
	if err != nil {
		return nil, fmt.Errorf("%w: list.dirs %q: %w", ErrInvalid, l.Dirs, err)
	}
	re, err := regexp.Compile(l.Parse.Pattern)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrInvalid, m.file.Name, err)
	}
	var pkgs []Package
	for _, f := range files {
		if pk, ok := matchPackage(re, toSlash(f), m.file.Name); ok {
			pk.Path = f
			pkgs = append(pkgs, m.probe(pk, f))
		}
	}
	return pkgs, nil
}

// listCmd parses the output of the list command, or the file that it
// writes.
func (m *Manager) listCmd(ctx context.Context) ([]Package, error) {
	l := m.file.List
	argv, err := template(l.Cmd).argv(m.vars)
	if err != nil {
		return nil, err
	}
	out, err := m.env.run(ctx, listTimeout, argv)
	if err != nil {
		return nil, fmt.Errorf("list %s: %w", m.file.Name, err)
	}
	if l.File != "" {
		if out, err = m.readListFile(); err != nil {
			return nil, err
		}
	}
	return l.Parse.packages(out, m.file.Name)
}

// readListFile reads the file that the list command wrote.
func (m *Manager) readListFile() ([]byte, error) {
	p, err := template(m.file.List.File).expand(m.vars)
	if err != nil {
		return nil, err
	}
	out, err := os.ReadFile(p)
	if err != nil {
		return nil, fmt.Errorf("list %s: %w", m.file.Name, err)
	}
	return out, nil
}

// matchPath matches the owner path templates against one step of the link
// chain of path.
func (m *Manager) matchPath(ctx context.Context, path, step string) (Package, bool) {
	s := toSlash(step)
	for _, re := range m.owners {
		g := re.FindStringSubmatch(s)
		if g == nil {
			continue
		}
		pk := Package{Manager: m.file.Name}
		if i := re.SubexpIndex("name"); i > 0 {
			pk.Name = g[i]
		}
		if i := re.SubexpIndex("version"); i > 0 {
			pk.Version = g[i]
		}
		return m.complete(ctx, pk, path, step), true
	}
	return Package{}, false
}

// complete fills the name and the version of a package that a path matched:
// from the list (by install path, by command, by name), else from the probe.
func (m *Manager) complete(ctx context.Context, pk Package, path, step string) Package {
	listed, _ := m.List(ctx) // a list error leaves the path facts
	base := filepath.Base(path)
	for _, l := range listed {
		switch {
		case l.Path != "" && strings.HasPrefix(toSlash(step), toSlash(l.Path)+"/"):
		case pk.Name == "" && slices.Contains(l.Bins, base):
		case pk.Name != "" && l.Name == pk.Name && (pk.Version == "" || l.Version == pk.Version):
		default:
			continue
		}
		pk.Name = l.Name
		pk.Version = cmp.Or(pk.Version, l.Version)
		pk.Bins = l.Bins
		pk.Source = l.Source
		if l.Path != "" {
			pk.Path = l.Path
		}
		break
	}
	if pk.Name == "" {
		pk.Name = base
	}
	if pk.Version == "" {
		pk = m.probe(pk, path)
	}
	return pk
}

// probe reads the version and the source from the file with no command.
func (m *Manager) probe(pk Package, path string) Package {
	if m.file.Probe != ProbeGoBuildInfo {
		return pk
	}
	if bi, ok := goBuildInfo(path); ok {
		pk.Version = cmp.Or(pk.Version, bi.Version)
		pk.Source = cmp.Or(pk.Source, bi.Source)
	}
	return pk
}

// ownerCmd asks the manager which package owns the path, then the real path.
func (m *Manager) ownerCmd(ctx context.Context, path, real string) (Package, bool, error) {
	re, err := regexp.Compile(m.file.Owner.Parse.Pattern)
	if err != nil {
		return Package{}, false, fmt.Errorf("%w: %s: %w", ErrInvalid, m.file.Name, err)
	}
	for _, p := range []string{path, real} {
		argv, err := template(m.file.Owner.Cmd).argv(m.values("", "", p))
		if err != nil {
			return Package{}, false, err
		}
		out, err := m.env.run(ctx, ownerTimeout, argv)
		if err != nil {
			continue // the manager does not own it
		}
		for _, l := range strings.Split(string(out), "\n") {
			if pk, ok := matchPackage(re, strings.TrimSpace(l), m.file.Name); ok {
				if pk.Version == "" {
					pk = m.complete(ctx, pk, path, real)
				}
				return pk, true, nil
			}
		}
		if real == path {
			break
		}
	}
	return Package{}, false, nil
}

// values gives the vars plus name, version and path when they are set.
func (m *Manager) values(name, version, path string) map[string]string {
	v := make(map[string]string, len(m.vars)+3)
	for k, x := range m.vars {
		v[k] = x
	}
	for k, x := range map[string]string{"name": name, "version": version, "path": path} {
		if x != "" {
			v[k] = x
		}
	}
	return v
}

// linkChain gives path, each link target after it, and last the real
// path. A Windows shim adds its target and the real path of the target.
func linkChain(path string) []string {
	chain := []string{path}
	cur := path
	for range 40 {
		t, err := os.Readlink(cur)
		if err != nil {
			break
		}
		if !filepath.IsAbs(t) {
			t = filepath.Join(filepath.Dir(cur), t)
		}
		cur = filepath.Clean(t)
		chain = append(chain, cur)
	}
	if real, err := filepath.EvalSymlinks(path); err == nil && real != chain[len(chain)-1] {
		chain = append(chain, real)
	}
	// A Windows shim (scoop, or <home>\bin) names its target in a sidecar.
	last := chain[len(chain)-1]
	if strings.EqualFold(filepath.Ext(last), ".exe") {
		if s, err := shimfile.Read(strings.TrimSuffix(last, filepath.Ext(last)) + shimfile.Ext); err == nil && s.Target != "" {
			chain = append(chain, s.Target)
			if real := throughJunctions(s.Target); real != s.Target {
				chain = append(chain, real)
			}
		}
	}
	return chain
}

// throughJunctions replaces each folder of p that is a link or a Windows
// junction (scoop apps\<name>\current) with its target. EvalSymlinks
// stops at a junction.
func throughJunctions(p string) string {
	vol := filepath.VolumeName(p)
	cur := vol
	for _, part := range strings.Split(strings.TrimPrefix(p[len(vol):], string(filepath.Separator)), string(filepath.Separator)) {
		cur = filepath.Join(cur+string(filepath.Separator), part)
		st, err := os.Lstat(cur)
		if err != nil {
			return p
		}
		if st.Mode()&(fs.ModeSymlink|fs.ModeIrregular) == 0 {
			continue
		}
		t, err := os.Readlink(cur)
		if err != nil {
			continue
		}
		if !filepath.IsAbs(t) {
			t = filepath.Join(filepath.Dir(cur), t)
		}
		cur = filepath.Clean(t)
	}
	return cur
}
