// Package harness writes the entries that the tool ledger keeps outside its
// home: the PATH block in shell files, the hook of each harness, the user
// PATH of Windows, and (later) the skill links and MCP entries of each
// harness. It never imports the root package.
package harness

import (
	"errors"
	"fmt"
)

// ID names an agent application.
type ID string

// The agent applications that the ledger knows.
const (
	Claude        ID = "claude"
	ClaudeDesktop ID = "claude-desktop"
	Codex         ID = "codex"
	OpenCode      ID = "opencode"
	OMP           ID = "omp"
	Grok          ID = "grok"
	Pi            ID = "pi"
	Cursor        ID = "cursor"
)

// ErrUnknownHarness means that a name is not an agent application of the
// list.
var ErrUnknownHarness = errors.New("harness: unknown harness")

// IDs gives each harness, in a fixed order.
func IDs() []ID {
	return []ID{Claude, ClaudeDesktop, Codex, OpenCode, OMP, Grok, Pi, Cursor}
}

// ParseID reads a harness name.
func ParseID(s string) (ID, error) {
	for _, id := range IDs() {
		if string(id) == s {
			return id, nil
		}
	}
	return "", fmt.Errorf("%w: %q", ErrUnknownHarness, s)
}
