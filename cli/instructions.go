package cli

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/urfave/cli/v3"

	toolbed "github.com/trebi-ai/agent-toolbed"
	"github.com/trebi-ai/agent-toolbed/harness"
)

func (a *app) instructionsCommand() *cli.Command {
	return &cli.Command{
		Name:  "instructions",
		Usage: "Show the global instructions: the one copy, and the file of each harness",
		Commands: []*cli.Command{
			a.instructionsDiffCommand(), a.instructionsImportCommand(), a.instructionsSetCommand(),
			a.instructionsScanCommand(),
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if err := args(cmd, 0, "no arguments"); err != nil {
				return err
			}
			b, err := a.open(ctx, cmd, false)
			if err != nil {
				return err
			}
			st, err := b.Instructions(ctx)
			if err != nil {
				return err
			}
			p := a.out(cmd)
			if p.json {
				return p.JSON(st)
			}
			return a.printInstructions(p, st)
		},
	}
}

func (a *app) instructionsDiffCommand() *cli.Command {
	return &cli.Command{
		Name:      "diff",
		Usage:     "Show the text change of each harness file from the one copy",
		ArgsUsage: "[harness]",
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if cmd.Args().Len() > 1 {
				return usageError{errors.New("diff: want at most one harness")}
			}
			var id harness.ID
			if s := cmd.Args().First(); s != "" {
				var err error
				if id, err = harness.ParseID(s); err != nil {
					return usageError{err}
				}
			}
			b, err := a.open(ctx, cmd, false)
			if err != nil {
				return err
			}
			diffs, err := b.InstructionDiff(ctx, id)
			if err != nil {
				return err
			}
			p := a.out(cmd)
			if p.json {
				return p.JSON(diffs)
			}
			return a.printInstructionDiff(p, diffs)
		},
	}
}

func (a *app) instructionsImportCommand() *cli.Command {
	return &cli.Command{
		Name:      "import",
		Usage:     "Adopt the global instruction file of a harness as the one copy",
		ArgsUsage: "<harness>",
		Flags: []cli.Flag{
			&cli.BoolFlag{Name: "dry-run", Usage: "show the change and write nothing"},
		},
		Action: a.instructionsImport,
	}
}

func (a *app) instructionsSetCommand() *cli.Command {
	return &cli.Command{
		Name:      "set",
		Usage:     "Set the source of the global instructions and the harnesses that link to it",
		ArgsUsage: "<source> [--harness ID]... [--off] [--dry-run] [--json]",
		Flags: []cli.Flag{
			&cli.StringSliceFlag{Name: "harness", Usage: "a harness that links to the one copy; repeat for each harness"},
			&cli.BoolFlag{Name: "off", Usage: "remove the instructions entry; each link becomes a plain file again"},
			&cli.BoolFlag{Name: "dry-run", Usage: "show the change and write nothing"},
		},
		Action: a.instructionsSet,
	}
}

// instructionsImport adopts the file of one harness as the one copy.
func (a *app) instructionsImport(ctx context.Context, cmd *cli.Command) error {
	if err := args(cmd, 1, "one harness"); err != nil {
		return err
	}
	if err := a.writer(cmd); err != nil {
		return err
	}
	id, err := harness.ParseID(cmd.Args().First())
	if err != nil {
		return usageError{err}
	}
	dry := cmd.Bool("dry-run")
	b, err := a.open(ctx, cmd, dry)
	if err != nil {
		return err
	}
	rep, err := b.ImportInstructions(ctx, id, toolbed.ImportInstructionsOptions{DryRun: dry})
	if errors.Is(err, toolbed.ErrNeedsAnswer) {
		return answerError{"no terminal: run again with --yes"}
	}
	if err != nil {
		return err
	}
	p := a.out(cmd)
	if p.json {
		return p.JSON(rep)
	}
	return a.printInstructionReport(p, rep, dry)
}

// instructionsSet writes the source and the harnesses to the user file.
func (a *app) instructionsSet(ctx context.Context, cmd *cli.Command) error {
	spec, err := instructionSpecFlags(cmd)
	if err != nil {
		return err
	}
	if err := a.writer(cmd); err != nil {
		return err
	}
	dry := cmd.Bool("dry-run")
	b, err := a.open(ctx, cmd, dry)
	if err != nil {
		return err
	}
	rep, err := b.SetInstructions(ctx, spec, toolbed.SetInstructionsOptions{DryRun: dry})
	if errors.Is(err, toolbed.ErrInvalid) {
		return usageError{err} // the source or a harness of the command is wrong
	}
	if err != nil {
		return err
	}
	p := a.out(cmd)
	if p.json {
		return p.JSON(rep)
	}
	return a.printInstructionReport(p, rep, dry)
}

func (a *app) instructionsScanCommand() *cli.Command {
	return &cli.Command{
		Name:      "scan",
		Usage:     "Check the CLAUDE.md and GEMINI.md of a folder tree: each one must point to the AGENTS.md next to it",
		ArgsUsage: "[root]",
		Flags: []cli.Flag{
			&cli.BoolFlag{Name: "fix", Usage: "replace each file with other text by @AGENTS.md, after a question and a backup"},
			&cli.BoolFlag{Name: "dry-run", Usage: "show the change and write nothing"},
		},
		Action: a.instructionsScan,
	}
}

// instructionsScan checks the instruction files of a folder tree. With no
// root, it reads the work folder.
func (a *app) instructionsScan(ctx context.Context, cmd *cli.Command) error {
	if cmd.Args().Len() > 1 {
		return usageError{errors.New("scan: want at most one root")}
	}
	fix := cmd.Bool("fix")
	if fix {
		if err := a.writer(cmd); err != nil {
			return err
		}
	}
	dry := cmd.Bool("dry-run")
	b, err := a.open(ctx, cmd, dry)
	if err != nil {
		return err
	}
	scan, err := b.ScanInstructions(ctx, toolbed.InstructionScanOptions{Root: cmd.Args().First(), Fix: fix, DryRun: dry})
	if errors.Is(err, toolbed.ErrNeedsAnswer) {
		return answerError{"no terminal: run again with --yes"}
	}
	if errors.Is(err, toolbed.ErrNotFound) {
		return usageError{err} // the root of the command is wrong
	}
	if err != nil {
		return err
	}
	p := a.out(cmd)
	if p.json {
		return p.JSON(scan)
	}
	return a.printInstructionScan(p, scan, dry)
}

// printInstructionScan writes one line for each instruction file of the
// scan. A file with other text names the line that a fix drops. A fix
// writes one line for each file. A scan that finds a file with other text
// and no fix names the command that fixes it.
func (a *app) printInstructionScan(p printer, scan toolbed.InstructionScan, dry bool) error {
	differs := false
	for _, f := range scan.Files {
		note := ""
		switch f.State {
		case toolbed.RepoInstructionDiffers:
			differs = true
			note = fmt.Sprintf("  (+%s not in AGENTS.md)", plural(f.Extra, "line"))
		case toolbed.RepoInstructionAlone:
			note = "  (no AGENTS.md next to it)"
		}
		if err := p.Line("%-8s %s%s", f.State, f.Path, note); err != nil {
			return err
		}
	}
	if len(scan.Files) == 0 {
		if err := p.Line("no CLAUDE.md or GEMINI.md below %s", a.tilde(scan.Root)); err != nil {
			return err
		}
	}
	for _, fix := range scan.Fixed {
		if err := p.Line("fixed    %s", a.tilde(fix.Path)); err != nil {
			return err
		}
	}
	if dry && len(scan.Fixed) > 0 {
		return p.Line("dry run: nothing written")
	}
	if differs && len(scan.Fixed) == 0 {
		return p.Line("Run: %s instructions scan --fix", a.opts.Name)
	}
	return nil
}

// printInstructions writes the source, the one copy, and one row for each
// harness.
func (a *app) printInstructions(p printer, st toolbed.InstructionsStatus) error {
	source := string(st.Source)
	if source == "" {
		source = "not managed"
	}
	if err := p.Line("source: %s", source); err != nil {
		return err
	}
	hash := st.Hash
	if hash == "" {
		hash = "no copy"
	} else {
		hash = hash[:len("sha256:")+12] + "…"
	}
	if err := p.Line("copy: %s · %s", a.tilde(st.Copy), hash); err != nil {
		return err
	}
	for _, n := range st.Notes {
		if err := p.Line("! %s", n); err != nil {
			return err
		}
	}
	t := p.Table("HARNESS", "PATH", "STATE", "NOTE")
	for _, f := range st.Files {
		t.Row(string(f.Harness), a.tilde(f.Path), string(f.State), f.Note)
	}
	return t.Flush()
}

// printInstructionDiff writes the text change of each differing harness
// file.
func (a *app) printInstructionDiff(p printer, diffs []toolbed.InstructionDiff) error {
	if len(diffs) == 0 {
		return p.Line("no file differs")
	}
	for _, d := range diffs {
		diff := strings.TrimSuffix(unifiedDiff(a.tilde(d.Path), d.Before, d.After), "\n")
		if err := p.Line("%s", diff); err != nil {
			return err
		}
	}
	return p.Line("Run: %s instructions import <harness> to make that text the one copy", a.opts.Name)
}

// printInstructionReport writes the report of an import or of a set of the
// instructions. A link that stays gives no line. A dry run shows the config
// change as a diff.
func (a *app) printInstructionReport(p printer, rep toolbed.InstructionImportReport, dry bool) error {
	var lines []string
	if rep.Harness != "" {
		verb := "adopted"
		if dry {
			verb = "would adopt"
		}
		lines = append(lines, fmt.Sprintf("instructions: %s %s as the one copy", verb, a.tilde(rep.From)))
		if !dry {
			lines = append(lines, "copy: "+a.tilde(rep.Copy))
		}
	}
	if rep.Config != nil && rep.Config.Changed {
		lines = append(lines, instructionConfigText(*rep.Config, dry))
	}
	if !dry && rep.Backup != "" {
		lines = append(lines, "backup: "+a.tilde(rep.Backup))
	}
	for _, ch := range rep.Sync {
		if ch.Action != harness.InstructionKeep {
			lines = append(lines, a.instructionLine(ch))
		}
	}
	if dry {
		lines = append(lines, "dry run: nothing written")
	} else if len(lines) == 0 {
		lines = append(lines, "instructions: no change")
	}
	for _, l := range lines {
		if err := p.Line("%s", l); err != nil {
			return err
		}
	}
	return nil
}

// instructionConfigText is the change of the user file: the changed lines,
// or a diff in a dry run.
func instructionConfigText(ch toolbed.Change, dry bool) string {
	name := filepath.Base(ch.File)
	diff := unifiedDiff(name, ch.Before, ch.After)
	if dry {
		return strings.TrimSuffix(diff, "\n")
	}
	var lines []string
	for _, l := range strings.Split(diff, "\n") {
		if strings.HasPrefix(l, "+") && !strings.HasPrefix(l, "+++") ||
			(strings.HasPrefix(l, "-") && !strings.HasPrefix(l, "---")) {
			lines = append(lines, l[:1]+" "+l[1:])
		}
	}
	return "config: " + strings.Join(lines, "; ")
}

// instructionLine is one change of a harness file: the harness, the action,
// and the path. A file that stays and a failed change are warnings.
func (a *app) instructionLine(ch harness.InstructionChange) string {
	mark, text := "", fmt.Sprintf("instructions: %s: %s %s", ch.Harness, ch.Action, a.tilde(ch.Path))
	if ch.Action == harness.InstructionLeave || ch.Err != nil {
		mark = "! "
	}
	if ch.Err != nil {
		text += ": " + ch.Err.Error()
	}
	return mark + text
}

// instructionSpecFlags reads the source argument and the harness flags of
// instructions set.
func instructionSpecFlags(cmd *cli.Command) (toolbed.InstructionSpec, error) {
	harnesses := cmd.StringSlice("harness")
	if cmd.Bool("off") {
		if cmd.Args().Len() > 0 || len(harnesses) > 0 {
			return toolbed.InstructionSpec{}, usageError{errors.New("--off takes no source and no --harness")}
		}
		return toolbed.InstructionSpec{}, nil
	}
	if cmd.Args().Len() != 1 {
		return toolbed.InstructionSpec{}, usageError{fmt.Errorf("%s: want one source, or --off", cmd.Name)}
	}
	src, err := toolbed.ParseSkillSource(cmd.Args().First())
	if err != nil {
		return toolbed.InstructionSpec{}, usageError{err}
	}
	spec := toolbed.InstructionSpec{From: src}
	for _, name := range harnesses {
		id, err := harness.ParseID(name)
		if err != nil {
			return spec, usageError{err}
		}
		spec.Harnesses = append(spec.Harnesses, id)
	}
	return spec, nil
}
