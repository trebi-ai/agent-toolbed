package cli

import (
	"context"
	"fmt"

	"github.com/urfave/cli/v3"

	toolbed "github.com/trebi-ai/agent-toolbed"
)

func (a *app) tokenCommand() *cli.Command {
	return &cli.Command{
		Name:      "token",
		Usage:     "Print a fresh token of a tool for a local server",
		ArgsUsage: "<tool>",
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "env", Usage: "the env name when the tool has more than one"},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if err := args(cmd, 1, "one tool"); err != nil {
				return err
			}
			b, err := a.open(ctx, cmd, false)
			if err != nil {
				return err
			}
			tok, err := b.Logins().Token(ctx, cmd.Args().First(), toolbed.TokenOptions{
				Env: cmd.String("env"), Getenv: a.opts.Getenv,
			})
			if err != nil {
				return err
			}
			p := a.out(cmd)
			if p.json {
				return p.JSON(tok)
			}
			if _, err := fmt.Fprintf(a.opts.Stdout, "%s\n", tok.Value); err != nil {
				return err
			}
			return nil
		},
	}
}
