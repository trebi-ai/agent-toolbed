package toolbed

import (
	"cmp"
	"context"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/trebi-ai/agent-toolbed/manager"
)

// BinEntry is one file in <home>/bin: a link to a copy, a stub, or a file
// that the tool did not write (no Target and no Stub).
type BinEntry struct {
	Command string `json:"command"`
	Target  string `json:"target,omitempty"`
	Tool    string `json:"tool,omitempty"`
	Stub    bool   `json:"stub,omitempty"`
}

// Bin is the folder <home>/bin. self is the argv that a stub runs.
type Bin struct {
	dir  string
	self []string
}

// BinReport is what Reconcile changed, or would change with DryRun.
type BinReport struct {
	Linked  []string `json:"linked,omitempty"`
	Stubbed []string `json:"stubbed,omitempty"`
	Removed []string `json:"removed,omitempty"`
}

// SelfCommand is the link to this program in <home>/bin. Reconcile keeps
// it and never removes it, also when a product writes it.
const SelfCommand = "toolbed"

func NewBin(dir string, self []string) Bin { return Bin{dir: dir, self: slices.Clone(self)} }

// Entries gives the files of the folder, sorted by command. On Windows a
// command is a shim executable with its sidecar, or a .cmd forwarder.
func (b Bin) Entries() ([]BinEntry, error) { return b.entries() }

// Link points command to target. A running shell never sees a gap: on
// unix the new link replaces the old one by a rename; on Windows the
// sidecar of the shim changes by a rename.
func (b Bin) Link(command, target string) error { return b.link(command, target) }

// Stub writes the entry that installs the tool at its first call, then
// runs it: a sh script on unix, a shim with no target on Windows.
func (b Bin) Stub(command, tool string) error { return b.stub(command, tool) }

// Remove removes the entry of command. A missing entry is no error.
func (b Bin) Remove(command string) error { return b.remove(command) }

// Reconcile makes <home>/bin match the declared tools. Each command of a
// tool with a copy (on PATH or a mise install) gets a link to it; a command
// with no copy gets a stub. The entry of a command that no layer declares
// goes. A file that the tool did not write stays. With DryRun it only
// reports.
func (b *Bed) Reconcile(ctx context.Context) (BinReport, error) {
	rep, _, err := b.reconcile(ctx, b.dryRun)
	return rep, err
}

// reconcile is Reconcile. With dry it only reports. It also gives the
// entry that each declared command needs.
func (b *Bed) reconcile(ctx context.Context, dry bool) (BinReport, map[string]BinEntry, error) {
	var rep BinReport
	bin := NewBin(b.home.Bin(), b.self)
	if !dry {
		bin.prepare()
	}
	entries, err := bin.Entries()
	if err != nil {
		return rep, nil, err
	}
	have := map[string]BinEntry{}
	for _, e := range entries {
		have[e.Command] = e
	}
	ms, err := b.managers(ctx)
	if err != nil {
		return rep, nil, err
	}
	want := b.wantBin(ctx, ms)
	for _, c := range slices.Sorted(maps.Keys(want)) {
		cur, exists := have[c]
		if err := b.setEntry(bin, want[c], cur, exists, dry, &rep); err != nil {
			return rep, nil, err
		}
	}
	for _, e := range entries {
		if _, ok := want[e.Command]; ok || e.Command == SelfCommand || !b.ours(e) {
			continue
		}
		rep.Removed = append(rep.Removed, e.Command)
		if !dry {
			if err := bin.Remove(e.Command); err != nil {
				return rep, nil, err
			}
		}
	}
	return rep, want, nil
}

// setEntry makes one entry match w. It keeps a file that the tool did not
// write, and a link to a file that exists where w is a stub.
func (b *Bed) setEntry(bin Bin, w, cur BinEntry, exists, dry bool, rep *BinReport) error {
	switch {
	case exists && !b.ours(cur):
		return nil
	case w.Target != "":
		if cur.Target == w.Target {
			return nil
		}
		rep.Linked = append(rep.Linked, w.Command)
		if dry {
			return nil
		}
		return bin.Link(w.Command, w.Target)
	case cur.Stub && cur.Tool == w.Tool, cur.Target != "" && fileExists(cur.Target):
		return nil
	}
	if dry {
		rep.Stubbed = append(rep.Stubbed, w.Command)
		return nil
	}
	if err := bin.Stub(w.Command, w.Tool); err != nil {
		return err
	}
	rep.Stubbed = append(rep.Stubbed, w.Command)
	return nil
}

// wantBin gives the entry that each declared command needs. An empty
// Target is a stub.
func (b *Bed) wantBin(ctx context.Context, ms []*manager.Manager) map[string]BinEntry {
	return b.wantBinTools(ctx, ms, b.linkOrder(), true)
}

// selfBinTarget gives the file that the self link points to. When the
// program runs through that link, the link path is only an argv, so the
// target is the file the link resolves to.
func (b *Bed) selfBinTarget() string {
	target := b.self[0]
	if filepath.Clean(target) != filepath.Clean(filepath.Join(b.home.Bin(), SelfCommand)) {
		return target
	}
	if real, err := filepath.EvalSymlinks(target); err == nil {
		return real
	}
	exe, err := os.Executable()
	if err != nil {
		return target
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		return real
	}
	return exe
}

// wantBinTools gives the entry that each command of tools needs. withSelf
// adds the link of the program itself.
func (b *Bed) wantBinTools(ctx context.Context, ms []*manager.Manager, tools []Declared, withSelf bool) map[string]BinEntry {
	want := map[string]BinEntry{}
	if withSelf && len(b.self) > 0 && commandName(b.self[0]) == SelfCommand {
		want[SelfCommand] = BinEntry{Command: SelfCommand, Target: b.selfBinTarget()}
	}
	for _, d := range tools {
		if !d.Spec.HasCommands(d.Name) {
			continue
		}
		cmds := b.binCommands(d)
		if len(cmds) == 1 && cmds[0] == d.Name && len(b.env.FindAll(d.Name, b.home.Bin())) == 0 {
			if bins := b.packageBins(ctx, ms, d.Name); len(bins) > 0 {
				cmds = bins
			}
		}
		targets := b.binTargets(ctx, ms, d.Name, cmds)
		for _, c := range cmds {
			if _, taken := want[c]; !taken {
				want[c] = BinEntry{Command: c, Target: targets[c], Tool: d.Name}
			}
		}
	}
	return want
}

// binTargets gives the file of each command: the copies on PATH, or the
// mise install when the copy on PATH does not have the locked version.
func (b *Bed) binTargets(ctx context.Context, ms []*manager.Manager, name string, cmds []string) map[string]string {
	onPath := map[string]string{}
	first := ""
	for _, c := range cmds {
		if paths := b.env.FindAll(c, b.home.Bin()); len(paths) > 0 {
			onPath[c] = paths[0]
			first = cmp.Or(first, paths[0])
		}
	}
	e, ok := b.lock.Entry(name)
	if !ok || (first != "" && b.copyMatches(ctx, ms, name, first, e)) {
		return onPath
	}
	dir := b.installDir(ctx, name, e)
	if dir == "" {
		return onPath
	}
	targets := map[string]string{}
	for _, c := range cmds {
		if p := findCommand(dir, c); p != "" {
			targets[c] = p
		}
	}
	return targets
}

// copyMatches is true when the version_match of the tool accepts the copy,
// or when one of the two versions is not known.
func (b *Bed) copyMatches(ctx context.Context, ms []*manager.Manager, name, path string, e LockEntry) bool {
	pk, err := b.owner(ctx, ms, path)
	return err == nil && (e.Version == "" || pk.Version == "" || b.accepts(name, e.Version, pk.Version))
}

// packageBins gives the commands of a package of that name on this
// machine, for a tool whose commands have other names.
func (b *Bed) packageBins(ctx context.Context, ms []*manager.Manager, name string) []string {
	for _, m := range ms {
		pkgs, err := m.List(ctx)
		if err != nil {
			continue
		}
		for _, pk := range pkgs {
			if pk.Name != name {
				continue
			}
			if bins, err := m.Bins(ctx, pk); err == nil && len(bins) > 0 {
				return bins
			}
		}
	}
	return nil
}

// linkOrder gives the declared tools in the order that they get a link:
// the tool of the higher layer first, then by name.
func (b *Bed) linkOrder() []Declared {
	tools := b.Set().Tools()
	slices.SortStableFunc(tools, func(x, y Declared) int {
		return slices.Index(layerNames(), x.Layer) - slices.Index(layerNames(), y.Layer)
	})
	return tools
}

// binCommands gives the commands of a tool in <home>/bin: the bins of the
// config, else the bins of the lock, else the name.
func (b *Bed) binCommands(d Declared) []string {
	if len(d.Spec.Bins) > 0 {
		return d.Spec.Bins
	}
	if e, ok := b.lock.Entry(d.Name); ok && len(e.Bins) > 0 {
		return e.Bins
	}
	return []string{d.Name}
}

// ours is true for an entry that the tool wrote: a stub, or a link into a
// folder on PATH or into the mise data folder.
func (b *Bed) ours(e BinEntry) bool {
	if e.Stub {
		return true
	}
	if e.Target == "" {
		return false
	}
	if e.Command == SelfCommand {
		return true
	}
	dir := filepath.Dir(e.Target)
	for _, p := range b.env.Path {
		if p != "" && b.samePath(p, dir) && !b.samePath(p, b.home.Bin()) {
			return true
		}
	}
	data := b.miseData()
	return data != "" && b.under(e.Target, data)
}

// samePath compares two paths. Windows paths have no case.
func (b *Bed) samePath(x, y string) bool {
	x, y = filepath.Clean(x), filepath.Clean(y)
	if b.platform.OS() == "windows" {
		return strings.EqualFold(x, y)
	}
	return x == y
}

// under is true when p is in the folder dir.
func (b *Bed) under(p, dir string) bool {
	prefix := dir + string(filepath.Separator)
	if b.platform.OS() == "windows" {
		return len(p) > len(prefix) && strings.EqualFold(p[:len(prefix)], prefix)
	}
	return strings.HasPrefix(p, prefix)
}

// miseData is the mise data folder: MISE_DATA_DIR, else
// %LOCALAPPDATA%\mise on Windows, else $XDG_DATA_HOME/mise, else
// ~/.local/share/mise.
func (b *Bed) miseData() string {
	get := b.env.Getenv
	if get == nil {
		get = func(string) string { return "" }
	}
	if d := get("MISE_DATA_DIR"); d != "" {
		return filepath.Clean(d)
	}
	if d := get("LOCALAPPDATA"); d != "" && b.platform.OS() == "windows" {
		return filepath.Join(d, "mise")
	}
	if d := get("XDG_DATA_HOME"); d != "" {
		return filepath.Join(d, "mise")
	}
	if b.env.Home == "" {
		return ""
	}
	return filepath.Join(b.env.Home, ".local", "share", "mise")
}

// findCommand finds an executable file named command in an install
// folder: at the root, in bin/, else at most three levels down. On
// Windows the file ends with .exe, .cmd or .bat.
func findCommand(dir, command string) string {
	for _, d := range []string{dir, filepath.Join(dir, "bin")} {
		for _, ext := range programExts() {
			if p := filepath.Join(d, command+ext); isExecutable(p) {
				return p
			}
		}
	}
	found := ""
	_ = filepath.WalkDir(dir, func(p string, de os.DirEntry, err error) error { //nolint:errcheck // a walk error is "not found"
		if err != nil || found != "" {
			return filepath.SkipDir
		}
		if de.IsDir() && strings.Count(strings.TrimPrefix(p, dir), string(filepath.Separator)) > 3 {
			return filepath.SkipDir
		}
		if !de.IsDir() && commandName(p) == command && isExecutable(p) {
			found = p
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

// isExecutable is true for a file that can run: a file with an exec bit,
// or on Windows a file with a program end.
func isExecutable(p string) bool {
	st, err := os.Stat(p)
	if err != nil || st.IsDir() {
		return false
	}
	if runtime.GOOS == "windows" {
		return slices.Contains(programExts()[:3], strings.ToLower(filepath.Ext(p)))
	}
	return st.Mode()&0o111 != 0
}

// programExts gives the file name ends of a program on this system.
func programExts() []string {
	if runtime.GOOS == "windows" {
		return []string{".exe", ".cmd", ".bat", ""}
	}
	return []string{""}
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
