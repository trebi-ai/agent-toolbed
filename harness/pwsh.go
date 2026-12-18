package harness

import (
	"fmt"
	"path/filepath"
	"strings"
)

// PwshProfiles gives the "current user, all hosts" profile of each
// PowerShell that is installed. On Windows: PowerShell 7 when installed
// says pwsh is there, and Windows PowerShell 5.1 always. docs is the
// Documents folder of the user (a known folder, because OneDrive can move
// it). On other systems: ~/.config/powershell/profile.ps1 when pwsh is
// there.
func PwshProfiles(goos, docs, home string, installed func(string) bool) []string {
	has := installed != nil && installed("pwsh")
	if goos != "windows" {
		if !has {
			return nil
		}
		return []string{filepath.Join(home, ".config", "powershell", "profile.ps1")}
	}
	if docs == "" {
		docs = filepath.Join(home, "Documents")
	}
	var out []string
	if has {
		out = append(out, filepath.Join(docs, "PowerShell", "profile.ps1"))
	}
	return append(out, filepath.Join(docs, "WindowsPowerShell", "profile.ps1"))
}

// pwshEnv is Env for PowerShell. It has no not-found handler.
func (s Shell) pwshEnv(o EnvOptions, system []string) string {
	var b strings.Builder
	bin := s.quote(o.Bin)
	if o.Strict {
		fmt.Fprintf(&b, "$env:Path = @(%s) -join [IO.Path]::PathSeparator\n", strings.Join(s.list(append([]string{o.Bin}, system...)), ", "))
	} else {
		fmt.Fprintf(&b, "if (-not (($env:Path -split [IO.Path]::PathSeparator) -contains %s)) { $env:Path += [IO.Path]::PathSeparator + %s }\n", bin, bin)
	}
	for _, n := range o.Notices {
		fmt.Fprintf(&b, "[Console]::Error.WriteLine(%s)\n", s.quote(n))
	}
	return b.String()
}

func (s Shell) list(ws []string) []string {
	out := make([]string, len(ws))
	for i, w := range ws {
		out[i] = s.quote(w)
	}
	return out
}
