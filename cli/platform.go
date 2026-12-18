package cli

import (
	"cmp"
	"runtime"

	"github.com/trebi-ai/agent-toolbed/harness"
)

// goos gives the system of the hooks.
func (a *app) goos() string { return cmp.Or(a.opts.goos, runtime.GOOS) }

// defaultShell gives the shell of $SHELL. Windows with no $SHELL gives
// PowerShell.
func (a *app) defaultShell() (harness.Shell, bool) {
	if sh, ok := harness.ShellFromEnv(a.opts.Getenv("SHELL")); ok {
		return sh, true
	}
	if a.goos() == "windows" {
		return harness.Pwsh, true
	}
	return "", false
}

// systemPath gives the system folders of a strict PATH.
func (a *app) systemPath() []string {
	if a.goos() == "windows" {
		return harness.WindowsSystemPath(cmp.Or(a.opts.Getenv("SystemRoot"), `C:\Windows`))
	}
	return harness.SystemPath()
}
