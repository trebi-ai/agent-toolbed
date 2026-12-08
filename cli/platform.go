package cli

import (
	"cmp"
	"runtime"
	"time"

	"github.com/urfave/cli/v3"

	toolbed "github.com/trebi-ai/agent-toolbed"
	"github.com/trebi-ai/agent-toolbed/internal/hook"
	"github.com/trebi-ai/agent-toolbed/internal/shell"
)

// goos gives the system of the hooks.
func (a *app) goos() string { return cmp.Or(a.opts.goos, runtime.GOOS) }

// defaultShell gives the shell of $SHELL. Windows with no $SHELL gives
// PowerShell.
func (a *app) defaultShell() (shell.Shell, bool) {
	if sh, ok := shell.FromEnv(a.opts.Getenv("SHELL")); ok {
		return sh, true
	}
	if a.goos() == "windows" {
		return shell.Pwsh, true
	}
	return "", false
}

// shellTargets gives the targets of one shell: its start file, or the
// profile of each PowerShell.
func (a *app) shellTargets(cmd *cli.Command, sh shell.Shell, ed *shell.Editor) []hook.Target {
	if sh != shell.Pwsh {
		return []hook.Target{a.shellTarget(cmd, sh, ed)}
	}
	var out []hook.Target
	for _, p := range shell.PwshProfiles(a.goos(), a.documents(), a.userHome(), a.onPath) {
		out = append(out, hook.NewShellFile(sh, p, a.self(cmd), ed))
	}
	return out
}

// userPathTarget gives the target of the user PATH on Windows, else nil.
func (a *app) userPathTarget(cmd *cli.Command, dry bool) hook.Target {
	if a.goos() != "windows" {
		return nil
	}
	home := toolbed.NewHome(cmd.String("home"))
	p := registryUserPath(home.Backups())
	if a.opts.userPath != nil {
		p = hook.NewUserPath(a.opts.userPath, a.opts.Getenv, func() error { return nil }, home.Backups(), time.Now)
	}
	if p == nil {
		return nil
	}
	return hook.NewUserPathTarget(p, home.Bin(), dry)
}

// documents gives the Documents folder of the user, which holds the
// PowerShell profiles on Windows.
func (a *app) documents() string { return cmp.Or(a.opts.docs, documentsDir()) }

// onPath is true when a program of this name is on PATH.
func (a *app) onPath(name string) bool {
	_, ok := lookPath(name, a.opts.Getenv("PATH"))
	return ok
}

// systemPath gives the system folders of a strict PATH.
func (a *app) systemPath() []string {
	if a.goos() == "windows" {
		return shell.WindowsSystemPath(cmp.Or(a.opts.Getenv("SystemRoot"), `C:\Windows`))
	}
	return shell.SystemPath()
}
