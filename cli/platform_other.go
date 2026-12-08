//go:build !windows

package cli

import (
	toolbed "github.com/trebi-ai/agent-toolbed"
	"github.com/trebi-ai/agent-toolbed/internal/hook"
)

// documentsDir is empty: only Windows has the known folder.
func documentsDir() string { return "" }

// registryUserPath is nil: only Windows has the registry.
func registryUserPath(string) *hook.UserPath { return nil }

// policyChecks is empty: only Windows PowerShell has the policy.
func (a *app) policyChecks() []toolbed.Check { return nil }
