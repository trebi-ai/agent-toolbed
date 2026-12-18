package toolbed

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/trebi-ai/agent-toolbed/manager"
	"github.com/trebi-ai/agent-toolbed/statepack"
)

// StateOptions configures StatePlan, StatePack, and StatePackFile. Needs is
// an absolute needs file path.
type StateOptions struct {
	Tools []string
	Needs string
}

// StatePlan is the plan of a state pack. NoState are the selected tools
// with no state entry. Tools, Needs, and NeedsFile go to the archive
// manifest.
type StatePlan struct {
	Plan      *statepack.Plan `json:"plan"`
	NoState   []string        `json:"no_state,omitempty"`
	Tools     []string        `json:"-"`
	Needs     []string        `json:"-"`
	NeedsFile string          `json:"-"`
}

// execProbe runs a probe program from the PATH of the caller and gives its
// exit code. It shows no output.
type execProbe struct{ env manager.Env }

// probeTimeout stops a probe that waits, for example for a prompt.
const probeTimeout = 3 * time.Second

// Run runs the probe program.
func (p execProbe) Run(ctx context.Context, name string, args ...string) (int, error) {
	path, err := p.env.LookPath(name)
	if err != nil {
		return -1, err
	}
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	err = exec.CommandContext(ctx, path, args...).Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode(), nil
	}
	if err != nil {
		return -1, err
	}
	return 0, nil
}

// StatePlan opens the bed, selects the tools, and plans the pack. A named
// tool with no state entry is listed as no state; it can still have a
// login. An empty Tools selects the tools of the needs file, else each
// declared tool.
func (b *Bed) StatePlan(ctx context.Context, o StateOptions) (StatePlan, error) { //nolint:gocyclo // one branch per state source
	var sp StatePlan
	set, err := b.setWithNeeds(o.Needs)
	if err != nil {
		return sp, err
	}
	names := slices.Clone(o.Tools)
	named := len(names) > 0
	if o.Needs != "" {
		rf, err := LoadRepoFile(o.Needs)
		if err != nil {
			return sp, err
		}
		sp.Needs = rf.Needs
		sp.NeedsFile = filepath.ToSlash(b.tilde(o.Needs))
		if !strings.HasPrefix(sp.NeedsFile, "~/") {
			sp.NeedsFile = filepath.Base(o.Needs)
		}
		if !named {
			names, named = rf.Needs, true
		}
	}
	if !named {
		for _, d := range set.Tools() {
			names = append(names, d.Name)
		}
	}
	var entries []statepack.Entry
	for _, n := range names {
		d, ok := set.Lookup(n)
		if !ok {
			return sp, fmt.Errorf("%w: %s is not declared", ErrNotFound, n)
		}
		sp.Tools = append(sp.Tools, n)
		if d.Spec.State == nil {
			entries = append(entries, statepack.Entry{Tool: n})
			if named {
				sp.NoState = append(sp.NoState, n)
			}
			continue
		}
		entries = append(entries, statepack.Entry{Tool: n, Path: d.Spec.State.Path, Skip: d.Spec.State.Skip})
	}
	if sp.Needs == nil {
		sp.Needs = sp.Tools
	}
	if b.env.Home == "" {
		return sp, errors.New("state: no home folder: set HOME")
	}
	hints, err := statepack.NewLoginHints(execProbe{env: manager.Env{Path: filepath.SplitList(b.pathText())}}, b.platform.OS())
	if err != nil {
		return sp, err
	}
	storeLogins := b.stateStoreLogins(names, set)
	plan, err := statepack.NewPacker(b.env.Home, hints, b.log).Plan(ctx, entries)
	if err != nil && (!errors.Is(err, statepack.ErrNoState) || len(storeLogins) == 0) {
		return sp, err
	}
	if plan == nil {
		plan = &statepack.Plan{}
	}
	plan.Logins = append(plan.Logins, storeLogins...)
	sp.Plan = plan
	return sp, nil
}

// setWithNeeds gives the merged layers with the names of a needs file.
func (b *Bed) setWithNeeds(needs string) (Set, error) {
	set := b.Set()
	if needs == "" {
		return set, nil
	}
	rf, err := LoadRepoFile(needs)
	if err != nil {
		return Set{}, err
	}
	l := Layer{Name: LayerNeeds, Path: needs, Tools: map[string]ToolSpec{}}
	for _, n := range rf.Needs {
		l.Tools[n] = ToolSpec{}
	}
	return Merge(append(set.Layers(), l)...), nil
}

// StatePack asks before a large pack, then writes the archive to w.
func (b *Bed) StatePack(ctx context.Context, o StateOptions, w io.Writer) (StatePlan, error) {
	if err := b.writable(); err != nil {
		return StatePlan{}, err
	}
	sp, plan, err := b.packPlan(ctx, o)
	if err != nil {
		return sp, err
	}
	meta, err := b.packMeta(sp)
	if err != nil {
		return sp, err
	}
	if err := statepack.NewPacker(b.env.Home, nil, b.log).Pack(ctx, plan, meta, w); err != nil {
		return sp, err
	}
	b.emit(Event{Kind: EventProgress, Command: "state pack", Done: plan.Bytes, Total: plan.Bytes})
	return sp, nil
}

// StatePackFile asks before a large pack, then writes the archive to path
// through path.partial with mode 0600 and renames it.
func (b *Bed) StatePackFile(ctx context.Context, o StateOptions, path string) (StatePlan, error) {
	if err := b.writable(); err != nil {
		return StatePlan{}, err
	}
	sp, plan, err := b.packPlan(ctx, o)
	if err != nil {
		return sp, err
	}
	meta, err := b.packMeta(sp)
	if err != nil {
		return sp, err
	}
	partial := path + ".partial"
	f, err := os.OpenFile(partial, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return sp, fmt.Errorf("write %s: %w", partial, err)
	}
	err = f.Chmod(0o600)
	if err == nil {
		err = statepack.NewPacker(b.env.Home, nil, b.log).Pack(ctx, plan, meta, f)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(partial, path)
	}
	if err != nil {
		_ = os.Remove(partial) // the pack error wins
		return sp, fmt.Errorf("write %s: %w", path, err)
	}
	b.emit(Event{Kind: EventProgress, Command: "state pack", Done: plan.Bytes, Total: plan.Bytes})
	return sp, nil
}

// packPlan plans the pack and asks before a pack above statepack.LargeBytes.
func (b *Bed) packPlan(ctx context.Context, o StateOptions) (StatePlan, *statepack.Plan, error) {
	sp, err := b.StatePlan(ctx, o)
	if err != nil {
		return sp, nil, err
	}
	if sp.Plan.Bytes > statepack.LargeBytes {
		ok, err := b.confirm(ctx, Question{Kind: AskLargePack,
			Text: fmt.Sprintf("Pack %s of state?", byteSize(sp.Plan.Bytes))})
		if err != nil {
			return sp, sp.Plan, err
		}
		if !ok {
			return sp, sp.Plan, errors.New("state pack: stopped; nothing written")
		}
	}
	return sp, sp.Plan, nil
}

// packMeta gives the manifest data of a state plan.
func (b *Bed) packMeta(sp StatePlan) (statepack.PackMeta, error) {
	lock, err := b.LockText(sp.Tools)
	if err != nil {
		return statepack.PackMeta{}, err
	}
	return statepack.PackMeta{Needs: sp.Needs, NeedsFile: sp.NeedsFile, Lock: lock,
		ToolbedVersion: cmpOr(b.build, "devel"), Platform: string(b.platform)}, nil
}

// UnpackOptions configures StateUnpack.
type UnpackOptions struct {
	Tools          []string
	OverwriteNewer bool
	DryRun         bool
}

// UnpackReport is what StateUnpack wrote, or would write with DryRun.
type UnpackReport struct {
	Manifest statepack.Manifest      `json:"manifest"`
	Plan     *statepack.UnpackPlan   `json:"plan"`
	Result   *statepack.UnpackResult `json:"result"`
	Lock     LockMerge               `json:"lock"`
	Add      []string                `json:"add,omitempty"`
	Next     []string                `json:"next,omitempty"`
	DryRun   bool                    `json:"dry_run"`
}

// StateUnpack unpacks a state archive into the same folders below the user
// home and merges the lock entries.
func (b *Bed) StateUnpack(ctx context.Context, r io.Reader, o UnpackOptions) (UnpackReport, error) {
	dry := o.DryRun || b.dryRun
	rep := UnpackReport{DryRun: dry}
	if !dry {
		if err := b.writable(); err != nil {
			return rep, err
		}
	}
	if b.env.Home == "" {
		return rep, errors.New("state unpack: no home folder")
	}
	arc, err := statepack.OpenArchive(r)
	if err != nil {
		return rep, err
	}
	rep.Manifest = arc.Manifest()
	u := statepack.NewUnpacker(b.env.Home, b.home.Backups(), b.log)
	plan, err := u.Plan(ctx, arc, o.Tools)
	if err != nil {
		return rep, err
	}
	plan.OverwriteNewer = o.OverwriteNewer
	rep.Plan = plan
	apply := u.Unpack
	if dry {
		apply = u.Check
	}
	res, err := apply(ctx, arc, plan)
	rep.Result = res
	if err != nil {
		return rep, err
	}
	merge, err := b.mergeLock(ctx, arc.Lock(), dry)
	if err != nil {
		return rep, err
	}
	rep.Lock = merge
	set := b.Set()
	for _, n := range rep.Manifest.Needs {
		if _, ok := set.Lookup(n); !ok {
			rep.Add = append(rep.Add, n)
		}
	}
	next := b.name + " sync --locked"
	if rep.Manifest.NeedsFile != "" {
		next += " --needs " + rep.Manifest.NeedsFile
	}
	rep.Next = append(rep.Next, next)
	for _, l := range plan.Logins {
		rep.Next = append(rep.Next, l.Command)
	}
	return rep, nil
}

// byteSize writes a size as 512 B, 6.5 GB or 148 MB.
func byteSize(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	v := float64(n)
	unit := ""
	for _, u := range []string{"KB", "MB", "GB", "TB"} {
		v /= 1024
		unit = u
		if v < 1024 {
			break
		}
	}
	if v < 10 {
		return fmt.Sprintf("%.1f %s", v, unit)
	}
	return fmt.Sprintf("%.0f %s", v, unit)
}

// cmpOr gives a when it is not empty, else b.
func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
