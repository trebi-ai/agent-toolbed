package toolbed

import (
	"context"

	"github.com/trebi-ai/agent-toolbed/harness"
)

// SetupOptions configures Setup.
type SetupOptions struct {
	Shells    []harness.Shell
	Harnesses []harness.ID
	NoHooks   bool
	DryRun    bool
}

// SetupReport is what Setup found and changed, or would change with DryRun.
type SetupReport struct {
	Managers []string             `json:"managers"`
	Hooks    []harness.HookStatus `json:"hooks"`
	Notes    []string             `json:"notes,omitempty"`
	Bin      BinReport            `json:"bin"`
	DryRun   bool                 `json:"dry_run"`
}

// Setup makes the home, finds the managers, runs the hook setup unless
// NoHooks, and reconciles the links in <home>/bin.
func (b *Bed) Setup(ctx context.Context, o SetupOptions) (SetupReport, error) {
	dry := o.DryRun || b.dryRun
	rep := SetupReport{Managers: []string{}, Hooks: []harness.HookStatus{}, DryRun: dry}
	if !dry {
		if err := b.writable(); err != nil {
			return rep, err
		}
		if err := b.home.Ensure(); err != nil {
			return rep, err
		}
	}
	ms, err := b.Managers(ctx)
	if err != nil {
		return rep, err
	}
	for _, m := range ms {
		rep.Managers = append(rep.Managers, m.Name())
	}
	if !o.NoHooks {
		h := b.hooksWithDry(dry)
		setup, err := h.Setup(ctx, harness.HookSelect{Shells: o.Shells, Harnesses: o.Harnesses})
		if err != nil {
			return rep, err
		}
		if setup.Statuses != nil {
			rep.Hooks = setup.Statuses
		}
		rep.Notes = setup.Notes
	}
	bin, _, err := b.reconcile(ctx, dry)
	if err != nil {
		return rep, err
	}
	rep.Bin = bin
	return rep, nil
}
