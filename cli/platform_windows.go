package cli

import (
	"context"
	"strings"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	toolbed "github.com/trebi-ai/agent-toolbed"
	"github.com/trebi-ai/agent-toolbed/internal/hook"
)

// policyKey holds the execution policy of Windows PowerShell 5.1.
const policyKey = `Software\Microsoft\PowerShell\1\ShellIds\Microsoft.PowerShell`

// documentsDir gives the known folder Documents. OneDrive can move it, so
// %USERPROFILE%\Documents can be wrong.
func documentsDir() string {
	p, err := windows.KnownFolderPath(windows.FOLDERID_Documents, 0)
	if err != nil {
		return ""
	}
	return p
}

func registryUserPath(backups string) *hook.UserPath { return hook.NewRegistryUserPath(backups) }

// policyChecks give a note when Windows PowerShell 5.1 does not run a
// profile. The user PATH still has the tools.
func (a *app) policyChecks() []toolbed.Check {
	return []toolbed.Check{{Area: "shell", Run: func(context.Context) ([]toolbed.Finding, error) {
		policy := executionPolicy()
		if !strings.EqualFold(policy, "Restricted") && !strings.EqualFold(policy, "AllSigned") {
			return nil, nil
		}
		return []toolbed.Finding{{Subject: "Windows PowerShell", Level: toolbed.LevelNote,
			Text: "the execution policy " + policy + " stops profile.ps1; the user PATH still has the tools",
			Fix:  "Set-ExecutionPolicy -Scope CurrentUser RemoteSigned"}}, nil
	}}}
}

// executionPolicy gives the policy of the user, else of the machine,
// else Restricted, the default of a Windows client.
func executionPolicy() string {
	for _, root := range []registry.Key{registry.CURRENT_USER, registry.LOCAL_MACHINE} {
		k, err := registry.OpenKey(root, policyKey, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		v, _, err := k.GetStringValue("ExecutionPolicy")
		_ = k.Close() // a read-only key
		if err == nil && v != "" {
			return v
		}
	}
	return "Restricted"
}
