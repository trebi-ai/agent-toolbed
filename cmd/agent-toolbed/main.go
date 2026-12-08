// Command agent-toolbed is the generic CLI of the tool ledger.
package main

import (
	"context"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"

	toolbed "github.com/trebi-ai/agent-toolbed"
	"github.com/trebi-ai/agent-toolbed/cli"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = ""

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	userHome, _ := os.UserHomeDir() // empty gives a relative home; --home fixes it
	var self []string
	if exe, err := os.Executable(); err == nil {
		self = []string{exe}
	}
	code := cli.Run(ctx, cli.Options{
		Name:  "agent-toolbed",
		Home:  toolbed.DefaultDir(userHome, os.Getenv(toolbed.EnvHome)),
		Build: build(),
		Self:  self,
	}, os.Args)
	stop()
	os.Exit(code)
}

// build is the -X version, else the module version, else empty.
func build() string {
	if version != "" {
		return version
	}
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "(devel)" {
		return bi.Main.Version
	}
	return ""
}
