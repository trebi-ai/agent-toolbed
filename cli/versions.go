package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/urfave/cli/v3"

	toolbed "github.com/trebi-ai/agent-toolbed"
)

// pinView is the JSON of pin.
type pinView struct {
	toolbed.PinResult
	DryRun  bool `json:"dry_run"`
	Nothing bool `json:"nothing_to_pin,omitempty"`
}

func (a *app) pinCommand() *cli.Command {
	return &cli.Command{
		Name:      "pin",
		Usage:     "End a version mismatch: move the lock to the version of this machine, or keep the locked version as a second copy",
		ArgsUsage: "<tool>",
		Flags: []cli.Flag{
			&cli.BoolFlag{Name: "keep", Usage: "keep the locked version and install it as a second copy for strict runs"},
			&cli.BoolFlag{Name: "dry-run", Usage: "show the change and write nothing"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if err := args(cmd, 1, "one tool"); err != nil {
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
			res, err := b.Pin(ctx, cmd.Args().First(), toolbed.PinOptions{Keep: cmd.Bool("keep"), DryRun: dry})
			nothing := errors.Is(err, toolbed.ErrNoMismatch)
			if err != nil && !nothing {
				return err
			}
			p := a.out(cmd)
			if p.json {
				return p.JSON(pinView{PinResult: res, DryRun: dry, Nothing: nothing})
			}
			if nothing {
				return p.Line("nothing to pin: %s is %s here, and the lock accepts it (%s)", res.Tool, res.Local, res.From)
			}
			return a.printPin(p, res, cmd.Bool("keep"), dry)
		},
	}
}

func (a *app) doctorCommand() *cli.Command {
	return &cli.Command{
		Name:  "doctor",
		Usage: "Check the managers, the links, the versions, the lock, the collisions and the state",
		Flags: []cli.Flag{
			&cli.BoolFlag{Name: "fix", Usage: "fix the problems that have a fix; leave the notes"},
			&cli.BoolFlag{Name: "dry-run", Usage: "list the fixes and run none"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			fix, dry := cmd.Bool("fix"), cmd.Bool("dry-run")
			if fix {
				if err := a.writer(cmd); err != nil {
					return err
				}
			}
			b, err := a.open(ctx, cmd, dry)
			if err != nil {
				return err
			}
			rep, err := b.Doctor(ctx, toolbed.DoctorOptions{Fix: fix, DryRun: dry})
			if err != nil {
				return err
			}
			p := a.out(cmd)
			if p.json {
				err = p.JSON(rep)
			} else {
				err = a.printDoctor(p, rep, dry)
			}
			if err != nil {
				return err
			}
			if rep.Problems() > 0 {
				return exitError{ExitError}
			}
			return nil
		},
	}
}

func (a *app) printPin(p printer, res toolbed.PinResult, keep, dry bool) error {
	var lines []string
	if keep {
		lines = append(lines, fmt.Sprintf("✓ keeps %s for strict runs: a second copy through mise", res.From))
		if res.SecondCopy != "" {
			lines = append(lines, "  linked to "+res.SecondCopy)
		}
		lines = append(lines, fmt.Sprintf("  your shell keeps %s first on PATH; run %s pin %s to follow it", res.Local, a.opts.Name, res.Tool))
	} else {
		var from []string
		if res.Source != "" {
			from = append(from, string(res.Source))
		}
		if res.Platforms > 0 {
			from = append(from, fmt.Sprintf("%d platforms", res.Platforms))
		}
		line := fmt.Sprintf("✓ lock: %s %s → %s", res.Tool, res.From, res.To)
		if len(from) > 0 {
			line += " (" + strings.Join(from, ", ") + ")"
		}
		lines = append(lines, line, fmt.Sprintf("  other machines get %s at their next sync", res.To))
		for _, sp := range res.Skills {
			lines = append(lines, fmt.Sprintf("✓ skill %s: %s → %s", sp.Skill, sp.From, sp.To))
		}
	}
	for _, w := range res.Warnings {
		lines = append(lines, "! "+w)
	}
	if dry {
		lines = append(lines, "dry run: nothing written")
	}
	for _, l := range lines {
		if err := p.Line("%s", l); err != nil {
			return err
		}
	}
	return nil
}

func (a *app) printDoctor(p printer, rep toolbed.Report, dry bool) error {
	var lines []string
	for _, f := range rep.Fixed {
		lines = append(lines, "  ✓ fixed "+findingText(f, false))
	}
	if len(lines) > 0 {
		lines = append(lines, "")
	}
	width, area := 0, ""
	for _, f := range rep.Findings {
		width = max(width, len(f.Area))
	}
	fixable := 0
	for _, f := range rep.Findings {
		label := ""
		if f.Area != area {
			area = f.Area
			label = strings.ToUpper(f.Area[:1]) + f.Area[1:]
		}
		lines = append(lines, fmt.Sprintf("%-*s  %s %s", width, label, levelMark(f.Level), findingText(f, true)))
		if f.Fixable {
			fixable++
		}
	}
	lines = append(lines, a.doctorTail(rep, fixable, dry)...)
	for _, l := range lines {
		if err := p.Line("%s", l); err != nil {
			return err
		}
	}
	return nil
}

// doctorTail is the count line of doctor, and the fixes of a dry run.
func (a *app) doctorTail(rep toolbed.Report, fixable int, dry bool) []string {
	sum := fmt.Sprintf("\n%s, %s.", count(rep.Problems(), "problem"), count(rep.Notes(), "note"))
	if fixable > 0 && !dry {
		sum += fmt.Sprintf(" Run: %s doctor --fix", a.opts.Name)
	}
	lines := []string{sum}
	if dry {
		for _, f := range rep.Findings {
			if f.Fixable {
				lines = append(lines, "  would fix "+findingText(f, false))
			}
		}
		lines = append(lines, "dry run: nothing changed")
	}
	if len(rep.Fixed) > 0 && rep.Notes() > 0 {
		lines = append(lines, "  · notes are left for you")
	}
	return lines
}

// findingText is the subject, the text and, with fix, the command that
// fixes the finding.
func findingText(f toolbed.Finding, fix bool) string {
	s := f.Text
	if f.Subject != "" {
		s = f.Subject + ": " + s
	}
	if fix && f.Fix != "" && f.Level != toolbed.LevelOK {
		s += " → " + f.Fix
	}
	return s
}

func levelMark(l toolbed.Level) string {
	switch l {
	case toolbed.LevelProblem:
		return "✗"
	case toolbed.LevelNote:
		return "!"
	}
	return "✓"
}

// count writes "1 problem" or "2 problems".
func count(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}
