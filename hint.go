package toolbed

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/trebi-ai/agent-toolbed/manager"
)

// Hint tells where a command that is not on this machine is. Found are the
// packages of the managers of this machine. Sources come from the mise
// registry, when the pinned mise is in the cache. Add is the command that
// adds the tool.
type Hint struct {
	Command  string            `json:"command"`
	Declared bool              `json:"declared"`
	Found    []manager.Package `json:"found,omitempty"`
	Sources  []Source          `json:"sources,omitempty"`
	Registry bool              `json:"registry"`
	Add      string            `json:"add,omitempty"`
}

const hintTimeout = 2 * time.Second

// Hint searches the managers of this machine for command, together, with a
// timeout of 2 s. It never installs and never downloads.
func (b *Bed) Hint(ctx context.Context, command string) (Hint, error) {
	h := Hint{Command: command}
	if _, ok := b.declaring(command); ok {
		h.Declared = true
		return h, nil
	}
	h.Add = fmt.Sprintf("%s add %s && %s sync", b.name, command, b.name)
	ms, err := b.managers(ctx)
	if err != nil {
		return h, err
	}
	ctx, cancel := context.WithTimeout(ctx, hintTimeout)
	defer cancel()
	found := make([][]manager.Package, len(ms))
	var wg sync.WaitGroup
	for i, m := range ms {
		wg.Go(func() {
			pkgs, err := m.Search(ctx, command)
			if err != nil {
				b.log.Debug("search", "manager", m.Name(), "err", err)
			}
			found[i] = pkgs
		})
	}
	var reg []string
	if mi, err := b.mise(ctx, false); err == nil && mi != nil {
		h.Registry = true
		wg.Go(func() { reg, _ = mi.Registry(ctx, command) }) // no entry is "none"
	}
	wg.Wait()
	h.Found = slices.Concat(found...)
	for _, r := range reg {
		h.Sources = appendSource(h.Sources, r)
	}
	return h, nil
}

// Text gives the hint as the lines for a terminal. name is the command
// line of the CLI.
func (h Hint) Text(name string) []string {
	if h.Declared {
		return []string{fmt.Sprintf("%s is in your toolbed but not on this machine. Run: %s sync", h.Command, name)}
	}
	var found []string
	if h.Registry {
		if len(h.Sources) == 0 {
			found = append(found, "registry (none)")
		}
		for _, s := range h.Sources {
			found = append(found, fmt.Sprintf("%s (%s)", s.Backend(), s.Name()))
		}
	}
	for _, p := range h.Found {
		found = append(found, strings.TrimSpace(p.Manager+" "+p.Name+" "+p.Version))
	}
	line := h.Command + " is not in your toolbed."
	if len(found) > 0 {
		line += " Found: " + strings.Join(found, ", ")
	}
	return []string{line, "  " + h.Add}
}
