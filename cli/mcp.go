package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/urfave/cli/v3"

	toolbed "github.com/trebi-ai/agent-toolbed"
	"github.com/trebi-ai/agent-toolbed/harness"
)

func (a *app) mcpCommand() *cli.Command {
	return &cli.Command{
		Name:  "mcp",
		Usage: "Use an MCP server: run the bridge, run a local server, list, or show the status",
		Commands: []*cli.Command{
			a.mcpConnectCommand(),
			a.mcpExecCommand(),
			a.mcpLoginCommand(),
			a.mcpLogoutCommand(),
			a.mcpLsCommand(),
			a.mcpStatusCommand(),
		},
	}
}

func (a *app) mcpExecCommand() *cli.Command {
	return &cli.Command{
		Name:      "exec",
		Usage:     "Run a local MCP server with its token in the env",
		ArgsUsage: "<tool>",
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if err := args(cmd, 1, "one tool"); err != nil {
				return err
			}
			b, err := a.open(ctx, cmd, false)
			if err != nil {
				return err
			}
			plan, err := b.MCPExec(ctx, cmd.Args().First(), toolbed.MCPExecOptions{Getenv: a.opts.Getenv})
			if err != nil {
				return err
			}
			env := append(slices.Clone(plan.Env), "PATH="+a.pathWithBinLast(cmd))
			code, err := a.opts.Exec(plan.Path, plan.Argv, env)
			if err != nil {
				return err
			}
			if code != 0 {
				return exitError{code}
			}
			return nil
		},
	}
}

// pathWithBinLast gives PATH with the tools folder last.
func (a *app) pathWithBinLast(cmd *cli.Command) string {
	bin := toolbed.NewHome(cmd.String("home")).Bin()
	var parts []string
	if p := a.opts.Getenv("PATH"); p != "" {
		parts = filepath.SplitList(p)
	}
	parts = slices.DeleteFunc(parts, func(p string) bool { return filepath.Clean(p) == filepath.Clean(bin) })
	parts = append(parts, bin)
	return strings.Join(parts, string(os.PathListSeparator))
}

func (a *app) mcpLsCommand() *cli.Command {
	return &cli.Command{
		Name:      "ls",
		Usage:     "List the MCP servers, or the entries in the harness files with --found",
		ArgsUsage: "[tool...]",
		Flags: []cli.Flag{
			&cli.BoolFlag{Name: "found", Usage: "list the entries that the harness files have"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			b, err := a.open(ctx, cmd, false)
			if err != nil {
				return err
			}
			p := a.out(cmd)
			if cmd.Bool("found") {
				rows, err := b.FoundMCP(ctx)
				if err != nil {
					return err
				}
				if p.json {
					return p.JSON(rows)
				}
				for _, r := range rows {
					owner := "yours"
					if r.Owned {
						owner = "toolbed"
					}
					line := fmt.Sprintf("%s %s %s %s", r.Harness, r.Name, mcpEndpoint(r.Command, r.Args, r.URL), owner)
					if err := p.Line("%s", line); err != nil {
						return err
					}
				}
				return nil
			}
			servers, err := b.MCPServers(ctx, toolbed.MCPServersOptions{Tools: cmd.Args().Slice()})
			if err != nil {
				return err
			}
			if p.json {
				return p.JSON(servers)
			}
			for _, s := range servers {
				line := fmt.Sprintf("%s %s %s %s", s.Name, s.Kind, mcpEndpoint(s.Command, s.Args, s.URL), s.Layer)
				if err := p.Line("%s", line); err != nil {
					return err
				}
			}
			return nil
		},
	}
}

func (a *app) whichMCP(ctx context.Context, cmd *cli.Command, name string) error {
	b, err := a.open(ctx, cmd, false)
	if err != nil {
		return err
	}
	w, err := b.WhichMCP(ctx, name)
	if err != nil {
		return err
	}
	p := a.out(cmd)
	if p.json {
		return p.JSON(w)
	}
	return a.printWhichMCP(p, w)
}

func (a *app) printWhichMCP(p printer, w toolbed.WhichMCP) error {
	line := fmt.Sprintf("%s: mcp server of %s in %s · %s · %s",
		w.Server.Name, w.Server.Tool, w.Layer, w.Server.Kind, mcpEndpoint(w.Server.Command, w.Server.Args, w.Server.URL))
	if err := p.Line("%s", line); err != nil {
		return err
	}
	for _, pl := range w.Placed {
		text := fmt.Sprintf("  %s %s", pl.Harness, pl.State)
		if pl.File != "" {
			text += " " + pl.File
		}
		if err := p.Line("%s", text); err != nil {
			return err
		}
	}
	return nil
}

func mcpEndpoint(command string, args []string, url string) string {
	if url != "" {
		return url
	}
	if len(args) == 0 {
		return command
	}
	return strings.Join(append([]string{command}, args...), " ")
}

func printSyncMCP(p printer, placements []harness.MCPPlacement) error {
	if len(placements) == 0 {
		return nil
	}
	byName := map[string][]string{}
	var names []string
	harnesses := map[harness.ID]bool{}
	for _, pl := range placements {
		if pl.State != harness.MCPPlacedOK {
			continue
		}
		if _, ok := byName[pl.Name]; !ok {
			names = append(names, pl.Name)
		}
		if !slices.Contains(byName[pl.Name], string(pl.Harness)) {
			byName[pl.Name] = append(byName[pl.Name], string(pl.Harness))
		}
		harnesses[pl.Harness] = true
	}
	slices.Sort(names)
	for _, n := range names {
		if err := p.Line("mcp %s → %s", n, strings.Join(byName[n], ", ")); err != nil {
			return err
		}
	}
	return p.Line("mcp: %d servers in %d harnesses", len(names), len(harnesses))
}

func (a *app) mcpConnectCommand() *cli.Command {
	return &cli.Command{
		Name:      "connect",
		Usage:     "Run the stdio bridge of a remote MCP server",
		ArgsUsage: "<tool>",
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if err := args(cmd, 1, "one tool"); err != nil {
				return err
			}
			b, err := a.open(ctx, cmd, false)
			if err != nil {
				return err
			}
			return b.MCPConnect(ctx, cmd.Args().First(), a.opts.Stdin, a.opts.Stdout)
		},
	}
}

func (a *app) mcpLoginCommand() *cli.Command {
	return &cli.Command{
		Name:      "login",
		Usage:     "Log in to the remote MCP server of a tool",
		ArgsUsage: "<tool>",
		Flags: []cli.Flag{
			&cli.StringSliceFlag{Name: "scope", Usage: "ask for one more scope; repeat for each scope"},
			&cli.IntFlag{Name: "port", Usage: "listen on this loopback port"},
		},
		Action: a.mcpLoginAction,
	}
}

func (a *app) mcpLoginAction(ctx context.Context, cmd *cli.Command) error {
	if err := args(cmd, 1, "one tool"); err != nil {
		return err
	}
	b, err := a.open(ctx, cmd, false)
	if err != nil {
		return err
	}
	tool := cmd.Args().First()
	logins := b.Logins()
	st, err := logins.MCPLogin(ctx, tool, toolbed.MCPLoginOptions{
		Scopes: cmd.StringSlice("scope"),
		Port:   cmd.Int("port"),
	})
	if err != nil {
		return err
	}
	if !st.LoggedIn {
		return nil
	}
	p := a.out(cmd)
	if st.Server != "" {
		if err := p.Line("→ %s asks for OAuth", st.Server); err != nil {
			return err
		}
	}
	line := "✓ logged in"
	if len(st.Scopes) > 0 {
		line += " · scopes " + strings.Join(st.Scopes, " ")
	}
	if st.Renewable {
		line += " · renews by itself"
	}
	if err := p.Line("%s", line); err != nil {
		return err
	}
	return p.Line("✓ token in the %s", logins.Backend())
}

func (a *app) mcpLogoutCommand() *cli.Command {
	return &cli.Command{
		Name:      "logout",
		Usage:     "End the login of a tool and remove its stored secrets",
		ArgsUsage: "<tool>",
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if err := args(cmd, 1, "one tool"); err != nil {
				return err
			}
			b, err := a.open(ctx, cmd, false)
			if err != nil {
				return err
			}
			return b.Logins().Logout(ctx, cmd.Args().First())
		},
	}
}

func (a *app) mcpStatusCommand() *cli.Command {
	return &cli.Command{
		Name:      "status",
		Usage:     "Show the login state of each MCP server",
		ArgsUsage: "[tool...]",
		Action: func(ctx context.Context, cmd *cli.Command) error {
			b, err := a.open(ctx, cmd, false)
			if err != nil {
				return err
			}
			rows, err := b.Logins().MCPStatus(ctx, cmd.Args().Slice())
			if err != nil {
				return err
			}
			p := a.out(cmd)
			if p.json {
				return p.JSON(rows)
			}
			for _, row := range rows {
				if err := p.Line("%s", mcpStatusLine(row)); err != nil {
					return err
				}
			}
			return nil
		},
	}
}

func mcpStatusLine(row toolbed.MCPStatus) string {
	st := row.Status
	line := fmt.Sprintf("%s %s", row.Tool, row.Kind)
	switch {
	case st.LoggedIn:
		line += " ✓"
		if !st.Expiry.IsZero() {
			line += " expires " + st.Expiry.Local().Format(time.Kitchen)
		}
		if st.Renewable {
			line += ", refresh token kept"
		}
	case st.Ended != nil:
		line += " ✗ ended: " + st.Ended.Reason
		if row.Fix != "" {
			line += " → " + row.Fix
		}
	default:
		line += " ✗ no login"
		if row.Fix != "" {
			line += " → " + row.Fix
		}
	}
	return line
}
