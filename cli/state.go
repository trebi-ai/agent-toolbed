package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/urfave/cli/v3"

	toolbed "github.com/trebi-ai/agent-toolbed"
	"github.com/trebi-ai/agent-toolbed/manager"
	"github.com/trebi-ai/agent-toolbed/statepack"
)

// stateOutput is the JSON of the state commands. NoState are the selected
// tools with no state entry. Add are the tools of the archive that this
// config does not declare. Next are the commands to run after an unpack.
type stateOutput struct {
	Plan    *statepack.Plan         `json:"plan,omitempty"`
	NoState []string                `json:"no_state,omitempty"`
	Unpack  *statepack.UnpackPlan   `json:"unpack,omitempty"`
	Result  *statepack.UnpackResult `json:"result,omitempty"`
	Lock    *toolbed.LockMerge      `json:"lock,omitempty"`
	Add     []string                `json:"add,omitempty"`
	Next    []string                `json:"next,omitempty"`
	File    string                  `json:"file,omitempty"`
	DryRun  bool                    `json:"dry_run"`
}

// stateSelection is the tools of one state command. needs and needsFile
// go to the manifest; tools get their lock entries in the archive.
type stateSelection struct {
	entries   []statepack.Entry
	noState   []string
	tools     []string
	needs     []string
	needsFile string
}

// execProbe runs a probe program from the PATH of the caller and gives
// its exit code. It shows no output.
type execProbe struct{ env manager.Env }

// probeTimeout stops a probe that waits, for example for a prompt.
const probeTimeout = 3 * time.Second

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

func (a *app) stateCommand() *cli.Command {
	needs := &cli.StringFlag{Name: "needs", Usage: "only the tools of this needs file"}
	return &cli.Command{
		Name:  "state",
		Usage: "Move the state folders of the tools (logins, connections, data) to another machine",
		Commands: []*cli.Command{
			{
				Name:      "ls",
				Usage:     "List the state folders, their sizes, and the logins that a folder copy does not move",
				ArgsUsage: "[tool...]",
				Flags:     []cli.Flag{needs},
				Action:    a.stateLs,
			},
			{
				Name:      "pack",
				Usage:     "Pack the state folders into one file. The file holds logins and secrets",
				ArgsUsage: "[tool...]",
				Flags: []cli.Flag{needs,
					&cli.StringFlag{Name: "output", Aliases: []string{"o"}, Usage: "the file to write, or - for stdout"},
					&cli.BoolFlag{Name: "dry-run", Usage: "show the plan and write nothing"},
				},
				Action: a.statePack,
			},
			{
				Name:      "unpack",
				Usage:     "Unpack a state file into the same folders below this home. A file that changes goes to a backup first",
				ArgsUsage: "<file|-> [tool...]",
				Flags: []cli.Flag{
					&cli.BoolFlag{Name: "overwrite-newer", Usage: "also overwrite a file that is newer here than in the archive"},
					&cli.BoolFlag{Name: "dry-run", Usage: "read the archive, show the changes and write nothing"},
				},
				Action: a.stateUnpack,
			},
		},
	}
}

func (a *app) stateLs(ctx context.Context, cmd *cli.Command) error {
	_, sel, plan, err := a.statePlan(ctx, cmd)
	if err != nil && !errors.Is(err, statepack.ErrNoState) {
		return err
	}
	p := a.out(cmd)
	if p.json {
		return p.JSON(stateOutput{Plan: plan, NoState: sel.noState})
	}
	if plan == nil {
		return p.Line("no state folders: %s add <tool> --state <folder>", a.opts.Name)
	}
	return a.printStatePlan(p, plan, sel.noState)
}

func (a *app) statePack(ctx context.Context, cmd *cli.Command) error {
	if err := a.writer(cmd); err != nil {
		return err
	}
	dry, out := cmd.Bool("dry-run"), cmd.String("output")
	if out == "" && !dry {
		return usageError{errors.New("state pack: want -o FILE, or -o - for stdout")}
	}
	b, sel, plan, err := a.statePlan(ctx, cmd)
	if err != nil {
		return err
	}
	// With -o -, the archive goes to stdout, so the text goes to stderr.
	p := printer{w: a.opts.Stdout, json: cmd.Bool("json")}
	if out == "-" {
		p.w = a.opts.Stderr
	}
	view := stateOutput{Plan: plan, NoState: sel.noState, File: out, DryRun: dry}
	if !p.json {
		if err := a.printStatePlan(p, plan, sel.noState); err != nil {
			return err
		}
	}
	if dry {
		if p.json {
			return p.JSON(view)
		}
		return p.Line("dry run: nothing written")
	}
	if err := a.confirmLarge(cmd, plan); err != nil {
		return err
	}
	if err := a.writePack(ctx, b, sel, plan, out); err != nil {
		return err
	}
	if p.json {
		return p.JSON(view)
	}
	name := "The archive"
	if out != "-" {
		name = out
	}
	return p.Line("%s holds logins and secrets of these tools. Send it only over a private channel.", name)
}

func (a *app) stateUnpack(ctx context.Context, cmd *cli.Command) error {
	if err := a.writer(cmd); err != nil {
		return err
	}
	if cmd.Args().Len() < 1 {
		return usageError{errors.New("state unpack: want a file, or - for stdin")}
	}
	dry := cmd.Bool("dry-run")
	arc, closeFile, err := a.openArchive(cmd.Args().First())
	if err != nil {
		return err
	}
	defer closeFile()
	b, err := a.open(ctx, cmd, dry)
	if err != nil {
		return err
	}
	if a.userHome() == "" {
		return errors.New("state unpack: no home folder: set HOME")
	}
	u := statepack.NewUnpacker(a.userHome(), b.Home().Backups(), nil)
	plan, err := u.Plan(ctx, arc, cmd.Args().Tail())
	if err != nil {
		return err
	}
	plan.OverwriteNewer = cmd.Bool("overwrite-newer")
	apply := u.Unpack
	if dry {
		apply = u.Check
	}
	res, err := apply(ctx, arc, plan)
	if err != nil {
		if p := a.out(cmd); !p.json && res != nil {
			_ = p.Line("unpack stopped after %d files: %v", res.Written, err) // the error wins
		}
		return err
	}
	merge, err := b.MergeLock(ctx, arc.Lock())
	if err != nil {
		return err
	}
	view := a.unpackView(b, arc.Manifest(), plan, res, merge, dry)
	p := a.out(cmd)
	if p.json {
		return p.JSON(view)
	}
	return a.printUnpack(p, view)
}

// confirmLarge asks before a pack above statepack.LargeBytes.
func (a *app) confirmLarge(cmd *cli.Command, plan *statepack.Plan) error {
	if plan.Bytes <= statepack.LargeBytes {
		return nil
	}
	ok, err := a.ask(cmd, fmt.Sprintf("Pack %s of state?", byteSize(plan.Bytes)))
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("state pack: stopped; nothing written")
	}
	return nil
}

// statePlan opens the bed, selects the tools and plans the pack.
func (a *app) statePlan(ctx context.Context, cmd *cli.Command) (*toolbed.Bed, stateSelection, *statepack.Plan, error) {
	var sel stateSelection
	needs := cmd.String("needs")
	if needs != "" && !filepath.IsAbs(needs) {
		wd, err := a.opts.Getwd()
		if err != nil {
			return nil, sel, nil, fmt.Errorf("work folder: %w", err)
		}
		needs = filepath.Join(wd, needs)
	}
	b, err := a.open(ctx, cmd, false, needs)
	if err != nil {
		return nil, sel, nil, err
	}
	if sel, err = a.selectState(cmd, b, needs); err != nil {
		return nil, sel, nil, err
	}
	if a.userHome() == "" {
		return nil, sel, nil, errors.New("state: no home folder: set HOME")
	}
	hints, err := statepack.NewLoginHints(execProbe{env: manager.Env{Path: filepath.SplitList(a.opts.Getenv("PATH"))}},
		cmp.Or(a.opts.loginGOOS, toolbed.CurrentPlatform().OS()))
	if err != nil {
		return nil, sel, nil, err
	}
	plan, err := statepack.NewPacker(a.userHome(), hints, nil).Plan(ctx, sel.entries)
	return b, sel, plan, err
}

// selectState gives the named tools, else the tools of the needs file,
// else each declared tool. A named tool with no state entry is listed as
// no state; it can still have a login.
func (a *app) selectState(cmd *cli.Command, b *toolbed.Bed, needsFile string) (stateSelection, error) {
	var sel stateSelection
	names := cmd.Args().Slice()
	named := len(names) > 0
	if needsFile != "" {
		rf, err := toolbed.LoadRepoFile(needsFile)
		if err != nil {
			return sel, err
		}
		sel.needs, sel.needsFile = rf.Needs, filepath.ToSlash(a.tilde(needsFile))
		if !strings.HasPrefix(sel.needsFile, "~/") {
			sel.needsFile = filepath.Base(needsFile)
		}
		if !named {
			names, named = rf.Needs, true
		}
	}
	set := b.Set()
	if !named {
		for _, d := range set.Tools() {
			names = append(names, d.Name)
		}
	}
	for _, n := range names {
		d, ok := set.Lookup(n)
		if !ok {
			return sel, fmt.Errorf("%w: %s is not declared", toolbed.ErrNotFound, n)
		}
		sel.tools = append(sel.tools, n)
		if d.Spec.State == nil {
			sel.entries = append(sel.entries, statepack.Entry{Tool: n})
			if named {
				sel.noState = append(sel.noState, n)
			}
			continue
		}
		sel.entries = append(sel.entries, statepack.Entry{Tool: n, Path: d.Spec.State.Path, Skip: d.Spec.State.Skip})
	}
	if sel.needs == nil {
		sel.needs = sel.tools
	}
	return sel, nil
}

// writePack writes the archive to out through out.partial with mode 0600,
// or to stdout for -.
func (a *app) writePack(ctx context.Context, b *toolbed.Bed, sel stateSelection, plan *statepack.Plan, out string) error {
	lock, err := b.LockText(sel.tools)
	if err != nil {
		return err
	}
	meta := statepack.PackMeta{Needs: sel.needs, NeedsFile: sel.needsFile, Lock: lock,
		ToolbedVersion: cmp.Or(a.opts.Build, "devel"), Platform: string(toolbed.CurrentPlatform())}
	packer := statepack.NewPacker(a.userHome(), nil, nil)
	if out == "-" {
		return packer.Pack(ctx, plan, meta, a.opts.Stdout)
	}
	if !filepath.IsAbs(out) {
		wd, err := a.opts.Getwd()
		if err != nil {
			return fmt.Errorf("work folder: %w", err)
		}
		out = filepath.Join(wd, out)
	}
	partial := out + ".partial"
	f, err := os.OpenFile(partial, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("write %s: %w", partial, err)
	}
	err = f.Chmod(0o600)
	if err == nil {
		err = packer.Pack(ctx, plan, meta, f)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(partial, out)
	}
	if err != nil {
		_ = os.Remove(partial) // the pack error wins
		return fmt.Errorf("write %s: %w", out, err)
	}
	return nil
}

// openArchive opens a state file, or stdin for -.
func (a *app) openArchive(name string) (*statepack.Archive, func(), error) {
	r := a.opts.Stdin
	done := func() {}
	if name != "-" {
		if !filepath.IsAbs(name) {
			wd, err := a.opts.Getwd()
			if err != nil {
				return nil, nil, fmt.Errorf("work folder: %w", err)
			}
			name = filepath.Join(wd, name)
		}
		f, err := os.Open(name)
		if err != nil {
			return nil, nil, fmt.Errorf("state unpack: %w", err)
		}
		r, done = f, func() { _ = f.Close() } // a read-only file
	}
	arc, err := statepack.OpenArchive(r)
	if err != nil {
		done()
		return nil, nil, err
	}
	return arc, done, nil
}

// unpackView collects the output of unpack: the tools to add and the next
// commands.
func (a *app) unpackView(b *toolbed.Bed, m statepack.Manifest, plan *statepack.UnpackPlan, res *statepack.UnpackResult,
	merge toolbed.LockMerge, dry bool) stateOutput {
	view := stateOutput{Unpack: plan, Result: res, Lock: &merge, DryRun: dry}
	set := b.Set()
	for _, n := range m.Needs {
		if _, ok := set.Lookup(n); !ok {
			view.Add = append(view.Add, n)
		}
	}
	next := a.opts.Name + " sync --locked"
	if m.NeedsFile != "" {
		next += " --needs " + m.NeedsFile
	}
	view.Next = append(view.Next, next)
	for _, l := range plan.Logins {
		view.Next = append(view.Next, l.Command)
	}
	return view
}

func (a *app) printStatePlan(p printer, plan *statepack.Plan, noState []string) error {
	t := p.Table()
	for _, it := range plan.Items {
		if !it.Exists {
			t.Row(it.Tool, it.Path, "not on this machine")
			continue
		}
		row := []string{it.Tool, it.Path, byteSize(it.Bytes)}
		if s := skippedText(it.Skipped); s != "" {
			row = append(row, s)
		}
		t.Row(row...)
	}
	for _, l := range plan.Logins {
		t.Row(l.Tool, loginText(l, "the new machine"))
	}
	for _, n := range noState {
		if !slices.ContainsFunc(plan.Logins, func(l statepack.Login) bool { return l.Tool == n }) {
			t.Row(n, "no state")
		}
	}
	if err := t.Flush(); err != nil {
		return err
	}
	var warns []statepack.Warning
	for _, it := range plan.Items {
		warns = append(warns, it.Warnings...)
	}
	for _, w := range append(warns, plan.Warnings...) {
		if w.Code == statepack.WarnPathMissing {
			continue
		}
		if err := p.Line("! %s", w.Text); err != nil {
			return err
		}
	}
	return nil
}

func (a *app) printUnpack(p printer, v stateOutput) error {
	t := p.Table()
	for _, tg := range v.Unpack.Targets {
		how := "new folder"
		if tg.Exists {
			how = fmt.Sprintf("merge: %d files change", tg.Overwrites)
		}
		t.Row(tg.Tool, tg.Path, byteSize(tg.Bytes), how)
	}
	for _, l := range v.Unpack.Logins {
		t.Row(l.Tool, loginText(l, "this machine"))
	}
	if err := t.Flush(); err != nil {
		return err
	}
	lines := a.unpackNotes(v)
	r := v.Result
	if v.DryRun {
		lines = append(lines, fmt.Sprintf("dry run: would write %d files, %d to back up in %s", r.Written, r.Backed, a.tilde(v.Unpack.Backup)))
	} else {
		lines = append(lines, fmt.Sprintf("unpacked %d files · %d backed up", r.Written, r.Backed))
		if r.Backed > 0 {
			lines = append(lines, "backup: "+a.tilde(v.Unpack.Backup))
		}
	}
	if r.Newer > 0 {
		lines = append(lines, fmt.Sprintf("%d files are newer here and stay; --overwrite-newer replaces them", r.Newer))
	}
	lines = append(lines, "Next: "+v.Next[0])
	for _, n := range v.Next[1:] {
		lines = append(lines, "Then: "+n)
	}
	for _, l := range lines {
		if err := p.Line("%s", l); err != nil {
			return err
		}
	}
	return nil
}

// unpackNotes gives the warnings, the lock changes and the tools to add.
func (a *app) unpackNotes(v stateOutput) []string {
	var lines []string
	for _, w := range append(v.Unpack.Warnings, v.Result.Warnings...) {
		lines = append(lines, "! "+w.Text)
	}
	added := "✓ lock: added"
	if v.DryRun {
		added = "lock: would add"
	}
	for _, c := range v.Lock.Added {
		lines = append(lines, fmt.Sprintf("%s %s %s", added, c.Tool, c.To))
	}
	for _, d := range v.Lock.Differs {
		lines = append(lines, fmt.Sprintf("! lock differs: %s %s vs %s; run %s pin or sync", d.Tool, d.Here, d.Other, a.opts.Name))
	}
	for _, n := range v.Add {
		lines = append(lines, fmt.Sprintf("! %s is not declared here: %s add %s", n, a.opts.Name, n))
	}
	return lines
}

// loginText tells what to do for a login that a folder copy does not move.
func loginText(l statepack.Login, where string) string {
	switch {
	case l.Store == "":
		return fmt.Sprintf("a login outside its folder → log in again on %s (%s)", where, l.Command)
	case l.Found:
		return fmt.Sprintf("%s → log in again on %s (%s)", l.Store, where, l.Command)
	}
	return fmt.Sprintf("%s: no login found (%s)", l.Store, l.Command)
}

// skippedText is "skipped bin 6.5 GB, logs 281 MB", with at most three paths.
func skippedText(s []statepack.Skipped) string {
	if len(s) == 0 {
		return ""
	}
	var parts []string
	for _, k := range s[:min(3, len(s))] {
		parts = append(parts, k.Rel+" "+byteSize(k.Bytes))
	}
	if len(s) > 3 {
		parts = append(parts, fmt.Sprintf("%d more", len(s)-3))
	}
	return "skipped " + strings.Join(parts, ", ")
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
