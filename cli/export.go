package cli

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/urfave/cli/v3"

	toolbed "github.com/trebi-ai/agent-toolbed"
)

func (a *app) exportCommand() *cli.Command {
	return &cli.Command{
		Name:      "export",
		Usage:     "Make a set of the tools, the lock, and the skills that only this machine has",
		ArgsUsage: "[tool...]",
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "from", Usage: "export the entries of this config file and its includes"},
			&cli.StringFlag{Name: "output", Aliases: []string{"o"}, Usage: "the file to write, or - for stdout (default -)"},
			&cli.BoolFlag{Name: "yaml", Usage: "write one text file when no skill must travel as files"},
			&cli.StringFlag{Name: "name", Usage: "the name of the set"},
			&cli.BoolFlag{Name: "dry-run", Usage: "ask the questions and show the set, and write nothing"},
		},
		Action: a.exportDo,
	}
}

func (a *app) exportDo(ctx context.Context, cmd *cli.Command) error {
	if err := a.writer(cmd); err != nil {
		return err
	}
	dry, out := cmd.Bool("dry-run"), cmd.String("output")
	if out == "" {
		out = "-"
	}
	b, err := a.open(ctx, cmd, dry)
	if err != nil {
		return err
	}
	name := cmd.String("name")
	if name == "" && out != "-" {
		name = b.ExportName(out)
		if name == "" {
			return fmt.Errorf("%w: output %s: use --name with lowercase letters, digits and -", toolbed.ErrInvalid, filepath.Base(out))
		}
	}
	o := toolbed.ExportOptions{Tools: cmd.Args().Slice(), From: cmd.String("from"), Name: name,
		YAML: cmd.Bool("yaml"), DryRun: dry}
	var buf bytes.Buffer
	rep, err := b.Export(ctx, o, &buf)
	if err != nil {
		return err
	}
	if !dry {
		if out == "-" {
			if _, err := a.opts.Stdout.Write(buf.Bytes()); err != nil {
				return fmt.Errorf("export: write: %w", err)
			}
		} else if err := writeExportFile(a, out, buf.Bytes()); err != nil {
			return err
		}
	}
	p := printer{w: a.opts.Stdout, json: cmd.Bool("json")}
	if out == "-" && !dry {
		p.w = a.opts.Stderr
	}
	if p.json {
		return p.JSON(rep)
	}
	return a.printExport(p, rep, out, dry, o.YAML)
}

func writeExportFile(a *app, out string, data []byte) error {
	path, err := a.resolvePath(out)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("export: make %s: %w", filepath.Dir(path), err)
	}
	part := path + ".partial"
	if err := os.WriteFile(part, data, 0o644); err != nil {
		return fmt.Errorf("export: write %s: %w", part, err)
	}
	if err := os.Chmod(part, 0o644); err != nil {
		_ = os.Remove(part) // the chmod error wins
		return fmt.Errorf("export: mode %s: %w", part, err)
	}
	if err := os.Rename(part, path); err != nil {
		_ = os.Remove(part) // the rename error wins
		return fmt.Errorf("export: rename %s: %w", path, err)
	}
	return nil
}

func (a *app) printExport(p printer, rep toolbed.ExportReport, out string, dry, yaml bool) error {
	var lines []string
	lines = append(lines, "tools    "+joinOrNone(rep.Tools, ", "))
	lines = append(lines, exportSkillLines(rep.Skills)...)
	if len(rep.MCP) > 0 {
		lines = append(lines, "mcp      "+strings.Join(rep.MCP, ", "))
	}
	if len(rep.Logins) > 0 {
		lines = append(lines, "logins   "+strings.Join(rep.Logins, ", "))
	} else {
		lines = append(lines, "logins   none needed")
	}
	for _, n := range rep.Notes {
		lines = append(lines, "! "+n)
	}
	lines = append(lines, "check    ✓ no file looks like a secret (.env, keys, tokens)")
	if dry {
		lines = append(lines, "dry run: nothing written")
	} else {
		digest := rep.SHA256
		if i := strings.Index(digest, ":"); i >= 0 {
			digest = digest[i+1:]
		}
		if len(digest) > 12 {
			digest = digest[:12] + "…"
		}
		lines = append(lines, fmt.Sprintf("✓ %s · %s · sha256 %s", out, byteSize(rep.Bytes), digest))
	}
	if yaml && !dry {
		lines = append(lines, "one text file: no skill needs files")
	}
	lines = append(lines, "no logins, no tokens, no binaries")
	for _, l := range lines {
		if err := p.Line("%s", l); err != nil {
			return err
		}
	}
	return nil
}

func exportSkillLines(skills []toolbed.ExportedSkill) []string {
	var lines []string
	for _, s := range skills {
		text := s.Name + "  "
		switch s.Travel {
		case toolbed.TravelCommand:
			text += "from the binary: not copied"
		case toolbed.TravelGit:
			text += "from git"
		case toolbed.TravelCopy:
			if s.Copy != nil {
				text += fmt.Sprintf("in the set, %d files, %s", s.Copy.Files, byteSize(s.Copy.Bytes))
			} else {
				text += "in the set"
			}
		case toolbed.TravelLeft:
			text += s.Note
		default:
			text += string(s.Travel)
		}
		if s.Travel == toolbed.TravelCommand && s.Note != "" {
			text += "; " + s.Note
		}
		lines = append(lines, "skills   "+text)
	}
	return lines
}

func joinOrNone(v []string, sep string) string {
	if len(v) == 0 {
		return "none"
	}
	return strings.Join(v, sep)
}
