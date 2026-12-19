package toolbed

import (
	"time"

	"github.com/trebi-ai/agent-toolbed/harness"
)

// Part is a part of a tool, or the instructions of the user.
type Part string

// The parts of a tool, then the instructions of the user.
const (
	PartCommands     Part = "commands"
	PartSkills       Part = "skills"
	PartMCP          Part = "mcp"
	PartLogin        Part = "login"
	PartInstructions Part = "instructions"
)

// Parts gives each part, in a fixed order.
func Parts() []Part { return []Part{PartCommands, PartSkills, PartMCP, PartLogin, PartInstructions} }

// EventKind names the kind of an Event.
type EventKind string

// The kinds of event.
const (
	EventStep     EventKind = "step"
	EventDone     EventKind = "done"
	EventProgress EventKind = "progress"
	EventNote     EventKind = "note"
	EventWarn     EventKind = "warn"
	// EventSkillChanged is a new hash of an own or local skill copy.
	EventSkillChanged EventKind = "skill_changed"
	// EventSkillPlaced is a change of the skill links of a harness.
	EventSkillPlaced EventKind = "skill_placed"
	// EventMCPPlaced is a change of an MCP entry of a harness.
	EventMCPPlaced EventKind = "mcp_placed"
	// EventInstructionPlaced is a change of the global instruction file of
	// a harness.
	EventInstructionPlaced EventKind = "instruction_placed"
	// EventSetExport is a set written by export.
	EventSetExport EventKind = "set_export"
	// EventSetAdd is a set added by add.
	EventSetAdd EventKind = "set_add"
	// EventSetRemove is a set removed by remove.
	EventSetRemove EventKind = "set_remove"
	// EventLoginStart is a started login of a tool.
	EventLoginStart EventKind = "login_start"
	// EventLoginDone is a finished login of a tool.
	EventLoginDone EventKind = "login_done"
)

// Event is one line of progress from a Bed command. Command is the name of
// the method (sync, lock, import, state pack). A step starts one unit of
// work (one tool, one part); the matching done ends it, with Err set on a
// failure. Progress counts bytes or items in Done of Total. An event never
// holds a secret or an env value.
type Event struct {
	Kind    EventKind  `json:"kind"`
	Command string     `json:"command"`
	Tool    string     `json:"tool,omitempty"`
	Part    Part       `json:"part,omitempty"`
	Harness harness.ID `json:"harness,omitempty"`
	Text    string     `json:"text,omitempty"`
	Done    int64      `json:"done,omitempty"`
	Total   int64      `json:"total,omitempty"`
	Err     string     `json:"error,omitempty"`
	At      time.Time  `json:"at"`
}

// emit sends one event to Options.Events when it is not nil. It fills At.
func (b *Bed) emit(e Event) {
	if e.At.IsZero() {
		e.At = time.Now()
	}
	if b.events != nil {
		b.events(e)
	}
}
