package toolbed

import (
	"context"
	"strings"

	"golang.org/x/sys/windows/registry"
)

// platformChecks are the checks of the shim in bin and the execution
// policy of Windows PowerShell 5.1.
func (b *Bed) platformChecks() []Check {
	return []Check{{"shim", b.checkShim}, {"shell", b.checkPolicy}}
}

// policyKey holds the execution policy of Windows PowerShell 5.1.
const policyKey = `Software\Microsoft\PowerShell\1\ShellIds\Microsoft.PowerShell`

// checkPolicy gives a note when Windows PowerShell 5.1 does not run a
// profile. The user PATH still has the tools.
func (b *Bed) checkPolicy(context.Context) ([]Finding, error) {
	policy := executionPolicy()
	if !strings.EqualFold(policy, "Restricted") && !strings.EqualFold(policy, "AllSigned") {
		return nil, nil
	}
	return []Finding{{Subject: "Windows PowerShell", Level: LevelNote,
		Text: "the execution policy " + policy + " stops profile.ps1; the user PATH still has the tools",
		Fix:  "Set-ExecutionPolicy -Scope CurrentUser RemoteSigned"}}, nil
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

// checkShim finds a missing shim program and an old shim in bin.
func (b *Bed) checkShim(_ context.Context) ([]Finding, error) {
	bin := NewBin(b.home.Bin(), b.self)
	if _, err := bin.shimSource(); err != nil {
		return []Finding{{Subject: ShimProgram, Level: LevelProblem, Text: err.Error(),
			Fix: "install " + b.name + " again: the release zip has " + ShimProgram}}, nil
	}
	ok, err := bin.shimCurrent()
	if err != nil {
		return nil, err
	}
	if !ok {
		f := Finding{Subject: `bin\.shim\shim.exe`, Level: LevelProblem, Text: "it is not the shim of this build", Fix: b.name + " doctor --fix"}
		return []Finding{f.WithFix(func(ctx context.Context) error { _, err := b.Reconcile(ctx); return err })}, nil
	}
	return []Finding{{Subject: ShimProgram, Level: LevelOK, Text: "the shim of this build"}}, nil
}
