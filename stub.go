package toolbed

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/trebi-ai/agent-toolbed/internal/filelock"
)

// StubOutcome is the result of a stub call. Path is the program to run.
// Line goes to stderr before it runs. A nonzero Exit means: do not run,
// exit with this code.
type StubOutcome struct {
	Path string `json:"path,omitempty"`
	Line string `json:"line,omitempty"`
	Exit int    `json:"exit"`
}

// ExitNotFound is the exit code of a command that is not on this machine.
const ExitNotFound = 127

// RunStub is the logic behind a stub in <home>/bin: it installs the tool of
// command when the config allows it, makes the link that replaces the stub,
// and gives the program to run. It holds the install lock, so two calls
// install once.
func (b *Bed) RunStub(ctx context.Context, command string) (StubOutcome, error) {
	l, err := filelock.Acquire(ctx, filepath.Join(b.home.Cache(), "install.lock"))
	if err != nil {
		return StubOutcome{}, err
	}
	defer func() { _ = l.Release() }() // the stub call is done
	bin := NewBin(b.home.Bin(), b.self)
	if t, ok := bin.target(command); ok {
		return StubOutcome{Path: t}, nil
	}
	d, ok := b.declaring(command)
	if !ok {
		return StubOutcome{Exit: ExitNotFound, Line: fmt.Sprintf("%s: %s is not in your toolbed. Run: %s add %s",
			b.name, command, b.name, command)}, nil
	}
	e, _ := b.lock.Entry(d.Name)
	if !b.autoInstall() {
		return StubOutcome{Exit: ExitNotFound, Line: fmt.Sprintf("%s: %s is in your toolbed but not on this machine. Run: %s sync",
			b.name, strings.TrimSpace(d.Name+" "+e.Version), b.name)}, nil
	}
	rep, err := b.sync(ctx, SyncOptions{Tools: []string{d.Name}})
	if err != nil {
		return StubOutcome{}, err
	}
	if len(rep.Results) != 1 {
		return StubOutcome{}, fmt.Errorf("stub %s: no plan for %s", command, d.Name)
	}
	r := rep.Results[0]
	s := r.Step
	switch s.Action {
	case ActionNeedsRoot:
		if b.platform.OS() == "windows" {
			return StubOutcome{Exit: ExitNotFound, Line: fmt.Sprintf("%s: %s needs %s, and %s never starts an admin process. Run in an admin terminal:\n  %s",
				b.name, d.Name, b.ManagerLabel(s.Manager), b.name, strings.Join(s.Argv, " "))}, nil
		}
		return StubOutcome{Exit: ExitNotFound, Line: fmt.Sprintf("%s: %s needs %s, and %s does not run sudo. Run:\n  %s",
			b.name, d.Name, b.ManagerLabel(s.Manager), b.name, strings.Join(s.Argv, " "))}, nil
	case ActionNoSource, ActionNone:
		return StubOutcome{Exit: ExitNotFound, Line: fmt.Sprintf("%s: %s is not on this machine: %s", b.name, d.Name, s.Note)}, nil
	}
	if r.Err != nil {
		return StubOutcome{}, fmt.Errorf("install %s: %w", d.Name, r.Err)
	}
	target, ok := bin.target(command)
	if !ok {
		return StubOutcome{}, fmt.Errorf("%s: no %s after the install of %s", b.name, command, d.Name)
	}
	return StubOutcome{Path: target, Line: b.installLine(s, e, target)}, nil
}

// installLine is the one line that a stub prints after an install.
func (b *Bed) installLine(s Step, e LockEntry, target string) string {
	switch s.Action {
	case ActionInstall:
		parts := []string{fmt.Sprintf("%s: installing %s %s from %s (%s)", b.name, s.Tool, s.Version, e.Source.Backend(), e.Source.Name())}
		if e.Source.binary() {
			parts = append(parts, "sha256 ✓")
		}
		if st, err := os.Stat(target); err == nil {
			parts = append(parts, sizeText(st.Size()))
		}
		return strings.Join(parts, " · ")
	case ActionSystem:
		line := fmt.Sprintf("%s: installing %s with %s", b.name, s.Tool, b.ManagerLabel(s.Manager))
		if s.Close {
			line += " · close version"
			if s.Note != "" {
				line += ": " + s.Note
			}
		}
		return line
	}
	return ""
}

func sizeText(n int64) string {
	switch {
	case n >= 1e6:
		return fmt.Sprintf("%.1f MB", float64(n)/1e6)
	case n >= 1e3:
		return fmt.Sprintf("%.0f kB", float64(n)/1e3)
	}
	return fmt.Sprintf("%d B", n)
}
