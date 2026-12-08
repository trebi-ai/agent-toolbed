package toolbed

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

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
const SelfCommand = "agent-toolbed"

// stubMarker starts each stub. The number is the format of the stub.
const stubMarker = "#!/bin/sh\n# agent-toolbed stub 1 tool="

func NewBin(dir string, self []string) Bin { return Bin{dir: dir, self: slices.Clone(self)} }

// Entries gives the files of the folder, sorted by command.
func (b Bin) Entries() ([]BinEntry, error) {
	des, err := os.ReadDir(b.dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", b.dir, err)
	}
	var out []BinEntry
	for _, de := range des {
		if strings.HasPrefix(de.Name(), ".") || de.IsDir() {
			continue
		}
		p := filepath.Join(b.dir, de.Name())
		e := BinEntry{Command: de.Name()}
		if de.Type()&os.ModeSymlink != 0 {
			if e.Target, err = os.Readlink(p); err != nil {
				return nil, fmt.Errorf("read %s: %w", p, err)
			}
		} else if tool, ok := stubTool(p); ok {
			e.Stub, e.Tool = true, tool
		}
		out = append(out, e)
	}
	return out, nil
}

// Link points command to target. It writes the link under a temporary name
// and renames it, so a running shell never sees a gap.
func (b Bin) Link(command, target string) error {
	if err := os.MkdirAll(b.dir, 0o700); err != nil {
		return fmt.Errorf("make %s: %w", b.dir, err)
	}
	tmp := filepath.Join(b.dir, fmt.Sprintf(".%s.%d.%d", command, os.Getpid(), time.Now().UnixNano()))
	if err := os.Symlink(target, tmp); err != nil {
		return fmt.Errorf("link %s: %w", command, err)
	}
	if err := os.Rename(tmp, filepath.Join(b.dir, command)); err != nil {
		_ = os.Remove(tmp) // the rename error wins
		return fmt.Errorf("link %s: %w", command, err)
	}
	return nil
}

// Stub writes a sh script that installs the tool at its first call, then
// runs it. On Windows it gives errors.ErrUnsupported.
func (b Bin) Stub(command, tool string) error {
	if runtime.GOOS == "windows" {
		return fmt.Errorf("stub %s: %w", command, errors.ErrUnsupported)
	}
	return writeFileMode(filepath.Join(b.dir, command), b.stubText(command, tool), 0o755)
}

// Remove removes the entry of command. A missing entry is no error.
func (b Bin) Remove(command string) error {
	if err := os.Remove(filepath.Join(b.dir, command)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove %s: %w", command, err)
	}
	return nil
}

// stubText runs self, else agent-toolbed from PATH when self is gone.
func (b Bin) stubText(command, tool string) []byte {
	var s bytes.Buffer
	s.WriteString(stubMarker + tool + "\n")
	call := "stub " + shellQuote(command) + ` -- "$@"`
	if len(b.self) > 0 {
		words := make([]string, len(b.self))
		for i, w := range b.self {
			words[i] = shellQuote(w)
		}
		fmt.Fprintf(&s, "if [ -x %s ]; then exec %s %s; fi\n", words[0], strings.Join(words, " "), call)
	}
	fmt.Fprintf(&s, "exec %s %s\n", SelfCommand, call)
	return s.Bytes()
}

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
	err := bin.Stub(w.Command, w.Tool)
	if errors.Is(err, errors.ErrUnsupported) {
		return nil
	}
	if err == nil {
		rep.Stubbed = append(rep.Stubbed, w.Command)
	}
	return err
}

// wantBin gives the entry that each declared command needs. An empty
// Target is a stub.
func (b *Bed) wantBin(ctx context.Context, ms []*manager.Manager) map[string]BinEntry {
	want := map[string]BinEntry{}
	if len(b.self) > 0 && commandName(b.self[0]) == SelfCommand {
		want[SelfCommand] = BinEntry{Command: SelfCommand, Target: b.self[0]}
	}
	for _, d := range b.linkOrder() {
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
		if p != "" && filepath.Clean(p) == dir && filepath.Clean(p) != filepath.Clean(b.home.Bin()) {
			return true
		}
	}
	data := b.miseData()
	return data != "" && strings.HasPrefix(e.Target, data+string(filepath.Separator))
}

// miseData is the mise data folder: MISE_DATA_DIR, else
// $XDG_DATA_HOME/mise, else ~/.local/share/mise.
func (b *Bed) miseData() string {
	get := b.env.Getenv
	if get == nil {
		get = func(string) string { return "" }
	}
	if d := get("MISE_DATA_DIR"); d != "" {
		return filepath.Clean(d)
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
// folder: at the root, in bin/, else at most three levels down.
func findCommand(dir, command string) string {
	for _, p := range []string{filepath.Join(dir, command), filepath.Join(dir, "bin", command)} {
		if isExecutable(p) {
			return p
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

// stubTool reads the tool of a stub file.
func stubTool(p string) (string, bool) {
	f, err := os.Open(p)
	if err != nil {
		return "", false
	}
	defer f.Close()
	head := make([]byte, 256)
	n, _ := io.ReadFull(f, head) // a short file is fine
	s := string(head[:n])
	if !strings.HasPrefix(s, stubMarker) {
		return "", false
	}
	tool, _, _ := strings.Cut(s[len(stubMarker):], "\n")
	return tool, true
}

// shellQuote quotes a word for sh.
func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func isExecutable(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir() && (runtime.GOOS == "windows" || st.Mode()&0o111 != 0)
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
