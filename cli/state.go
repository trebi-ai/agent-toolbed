package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/urfave/cli/v3"

	toolbed "github.com/trebi-ai/agent-toolbed"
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
	needs, err := a.stateNeeds(cmd)
	if err != nil {
		return err
	}
	b, err := a.open(ctx, cmd, false)
	if err != nil {
		return err
	}
	sp, err := b.StatePlan(ctx, toolbed.StateOptions{Tools: cmd.Args().Slice(), Needs: needs})
	if err != nil && !errors.Is(err, statepack.ErrNoState) {
		return err
	}
	p := a.out(cmd)
	if p.json {
		return p.JSON(stateOutput{Plan: sp.Plan, NoState: sp.NoState})
	}
	if sp.Plan == nil {
		return p.Line("no state folders: %s add <tool> --state <folder>", a.opts.Name)
	}
	return a.printStatePlan(p, sp.Plan, sp.NoState)
}

func (a *app) statePack(ctx context.Context, cmd *cli.Command) error {
	if err := a.writer(cmd); err != nil {
		return err
	}
	dry, out := cmd.Bool("dry-run"), cmd.String("output")
	if out == "" && !dry {
		return usageError{errors.New("state pack: want -o FILE, or -o - for stdout")}
	}
	needs, err := a.stateNeeds(cmd)
	if err != nil {
		return err
	}
	b, err := a.open(ctx, cmd, dry)
	if err != nil {
		return err
	}
	opts := toolbed.StateOptions{Tools: cmd.Args().Slice(), Needs: needs}
	sp, err := b.StatePlan(ctx, opts)
	if err != nil {
		return err
	}
	// With -o -, the archive goes to stdout, so the text goes to stderr.
	p := printer{w: a.opts.Stdout, json: cmd.Bool("json")}
	if out == "-" {
		p.w = a.opts.Stderr
	}
	view := stateOutput{Plan: sp.Plan, NoState: sp.NoState, File: out, DryRun: dry}
	if !p.json {
		if err := a.printStatePlan(p, sp.Plan, sp.NoState); err != nil {
			return err
		}
	}
	if dry {
		if p.json {
			return p.JSON(view)
		}
		return p.Line("dry run: nothing written")
	}
	if err := a.writeStatePack(ctx, b, opts, out); err != nil {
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

// writeStatePack writes the archive to stdout or to a file.
func (a *app) writeStatePack(ctx context.Context, b *toolbed.Bed, opts toolbed.StateOptions, out string) error {
	if out == "-" {
		_, err := b.StatePack(ctx, opts, a.opts.Stdout)
		return err
	}
	path, err := a.resolvePath(out)
	if err != nil {
		return err
	}
	_, err = b.StatePackFile(ctx, opts, path)
	return err
}

func (a *app) stateUnpack(ctx context.Context, cmd *cli.Command) error {
	if err := a.writer(cmd); err != nil {
		return err
	}
	if cmd.Args().Len() < 1 {
		return usageError{errors.New("state unpack: want a file, or - for stdin")}
	}
	dry := cmd.Bool("dry-run")
	r, closeFile, err := a.openArchive(cmd.Args().First())
	if err != nil {
		return err
	}
	defer closeFile()
	b, err := a.open(ctx, cmd, dry)
	if err != nil {
		return err
	}
	rep, err := b.StateUnpack(ctx, r, toolbed.UnpackOptions{
		Tools: cmd.Args().Tail(), OverwriteNewer: cmd.Bool("overwrite-newer"), DryRun: dry})
	if err != nil {
		if p := a.out(cmd); !p.json && rep.Result != nil {
			_ = p.Line("unpack stopped after %d files: %v", rep.Result.Written, err) // the error wins
		}
		return err
	}
	view := stateOutput{Unpack: rep.Plan, Result: rep.Result, Lock: &rep.Lock, Add: rep.Add, Next: rep.Next, DryRun: dry}
	p := a.out(cmd)
	if p.json {
		return p.JSON(view)
	}
	return a.printUnpack(p, view)
}

// stateNeeds gives the needs file of a state command as an absolute path.
func (a *app) stateNeeds(cmd *cli.Command) (string, error) {
	needs := cmd.String("needs")
	if needs == "" || filepath.IsAbs(needs) {
		return needs, nil
	}
	return a.resolvePath(needs)
}

// resolvePath gives path relative to the work folder.
func (a *app) resolvePath(path string) (string, error) {
	if filepath.IsAbs(path) {
		return path, nil
	}
	wd, err := a.opts.Getwd()
	if err != nil {
		return "", fmt.Errorf("work folder: %w", err)
	}
	return filepath.Join(wd, path), nil
}

// openArchive opens a state file, or stdin for -.
func (a *app) openArchive(name string) (io.Reader, func(), error) {
	if name == "-" {
		return a.opts.Stdin, func() {}, nil
	}
	path, err := a.resolvePath(name)
	if err != nil {
		return nil, nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, fmt.Errorf("state unpack: %w", err)
	}
	return f, func() { _ = f.Close() }, nil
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
		if !slicesContainsLogin(plan.Logins, n) {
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

// slicesContainsLogin is true when a tool has a login in a plan.
func slicesContainsLogin(logins []statepack.Login, tool string) bool {
	for _, l := range logins {
		if l.Tool == tool {
			return true
		}
	}
	return false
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
	store := string(l.Store)
	if l.Store == statepack.StoreToolbed {
		store = "toolbed"
		if l.Detail != "" {
			store = fmt.Sprintf("toolbed (%s)", l.Detail)
		}
	}
	switch {
	case l.Store == "":
		return fmt.Sprintf("a login outside its folder → log in again on %s (%s)", where, l.Command)
	case l.Found:
		return fmt.Sprintf("%s → log in again on %s (%s)", store, where, l.Command)
	}
	return fmt.Sprintf("%s: no login found (%s)", store, l.Command)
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
