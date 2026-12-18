package cli

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/urfave/cli/v3"

	toolbed "github.com/trebi-ai/agent-toolbed"
)

func (a *app) mcpCommand() *cli.Command {
	return &cli.Command{
		Name:  "mcp",
		Usage: "Use an MCP server: run the bridge, log in, log out, or show the status",
		Commands: []*cli.Command{
			a.mcpConnectCommand(),
			a.mcpLoginCommand(),
			a.mcpLogoutCommand(),
			a.mcpStatusCommand(),
		},
	}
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
