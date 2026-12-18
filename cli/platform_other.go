//go:build !windows

package cli

import toolbed "github.com/trebi-ai/agent-toolbed"

// policyChecks is empty: only Windows PowerShell has the policy.
func (a *app) policyChecks() []toolbed.Check { return nil }
