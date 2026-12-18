package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/trebi-ai/agent-toolbed/internal/fileedit"
)

// claudeHook is the SessionStart handler in the user settings.json of Claude
// Code. The handler writes PATH to $CLAUDE_ENV_FILE and prints the notices
// and the skills line as session context.
type claudeHook struct {
	settings string
	self     []string
	ed       *fileedit.Editor
	tested   bool
}

// handlerRef is one handler of a group, with its command.
type handlerRef struct {
	raw     json.RawMessage
	command string
}

const (
	// ClaudeTested becomes true when a live session shows that the hook
	// works. Until then Status gives untested and setup adds no hook.
	ClaudeTested = true
	// HookVersion is the shape of the hook command. Increase it when the
	// command changes.
	HookVersion = 1
	// sessionEvent is the hook event of the handler.
	sessionEvent = "SessionStart"
	// hookTimeout is the timeout of the handler, in seconds.
	hookTimeout = 5
	// hookMarker starts each command that toolbed adds.
	hookMarker = ": toolbed-hook="
)

// ErrNoProgram means that the hook command has no absolute program path.
var ErrNoProgram = errors.New("hook: the harness hook needs the absolute path of the program")

// newClaude makes the target of settings.json in claudeDir (~/.claude, or
// $CLAUDE_CONFIG_DIR). tested is ClaudeTested, except in a test.
func newClaude(claudeDir string, self []string, ed *fileedit.Editor, tested bool) *claudeHook {
	return &claudeHook{settings: filepath.Join(claudeDir, "settings.json"), self: self, ed: ed, tested: tested}
}

func (c *claudeHook) Name() string { return "claude" }

// Command is the handler command. It reads stdin and does nothing when the
// program is gone.
func (c *claudeHook) Command() string { return harnessCommand(c.self, "claude") }

// Add puts one handler in hooks.SessionStart. It keeps every other entry
// and the key order of the file.
func (c *claudeHook) Add(_ context.Context) (HookStatus, error) {
	if len(c.self) == 0 || !IsAbs(c.self[0]) {
		return c.status(HookMissing), ErrNoProgram
	}
	ed, err := c.ed.Edit(c.settings, func(cfg []byte) ([]byte, bool, error) {
		out, err := editTable(cfg, c.Command())
		return out, err == nil, err
	})
	if err != nil {
		return c.status(HookMissing), err
	}
	st := c.status(c.installed())
	st.Changed, st.Backup = ed.Changed, ed.Backup
	return st, nil
}

// Remove takes out only the handlers of toolbed. An event with no
// groups left and an empty hooks table go away.
func (c *claudeHook) Remove(_ context.Context) (HookStatus, error) {
	if _, err := os.Stat(c.settings); errors.Is(err, fs.ErrNotExist) {
		return c.status(HookMissing), nil
	}
	ed, err := c.ed.Edit(c.settings, func(cfg []byte) ([]byte, bool, error) {
		out, err := editTable(cfg, "")
		return out, err == nil, err
	})
	if err != nil {
		return c.status(HookInstalled), err
	}
	st := c.status(HookMissing)
	st.Changed, st.Backup = ed.Changed, ed.Backup
	return st, nil
}

// Status finds the handlers of toolbed in hooks.SessionStart.
func (c *claudeHook) Status(_ context.Context) (HookStatus, error) {
	cfg, err := os.ReadFile(c.settings)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return c.status(HookMissing), fmt.Errorf("read %s: %w", c.settings, err)
	}
	cmds, err := ourCommands(cfg)
	if err != nil {
		st := c.status(HookMissing)
		st.Note = err.Error()
		return st, nil
	}
	switch {
	case len(cmds) == 0:
		return c.status(HookMissing), nil
	case len(cmds) > 1:
		st := c.status(HookDuplicate)
		st.Note = fmt.Sprintf("%d toolbed handlers", len(cmds))
		return st, nil
	case cmds[0] != c.Command():
		return c.status(HookOutdated), nil
	}
	return c.status(c.installed()), nil
}

func (c *claudeHook) installed() HookState {
	if c.tested {
		return HookInstalled
	}
	return HookUntested
}

func (c *claudeHook) status(s HookState) HookStatus {
	return HookStatus{Target: c.Name(), File: c.settings, State: s}
}

// harnessCommand is the hook command line of a harness: the marker, then
// self with "hook session <harness>".
func harnessCommand(self []string, harness string) string {
	q := make([]string, len(self))
	for i, a := range self {
		if i == 0 {
			a = MSYSPath(a) // Claude Code runs a hook with Git Bash on Windows
		}
		q[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
	}
	prog := "''"
	if len(q) > 0 {
		prog = q[0]
	}
	return fmt.Sprintf("%s%d; if [ -x %s ]; then %s hook session %s; else cat >/dev/null; fi",
		hookMarker, HookVersion, prog, strings.Join(q, " "), harness)
}

// isOurs is true for a command that toolbed added.
func isOurs(cmd string) bool { return strings.HasPrefix(strings.TrimSpace(cmd), hookMarker) }

// editTable puts the handler with cmd in hooks.SessionStart, at the place
// of the first old handler, else at the end. An empty cmd removes each
// handler of toolbed.
func editTable(cfg []byte, cmd string) ([]byte, error) {
	cmds, err := ourCommands(cfg)
	if err != nil {
		return nil, err
	}
	if (cmd == "" && len(cmds) == 0) || (len(cmds) == 1 && cmds[0] == cmd) {
		return cfg, nil
	}
	root, hooks, err := readTable(cfg)
	if err != nil {
		return nil, err
	}
	var mine json.RawMessage
	if cmd != "" {
		if mine, err = handlerGroup(cmd); err != nil {
			return nil, err
		}
	}
	groups, err := sessionGroups(hooks)
	if err != nil {
		return nil, err
	}
	v, err := replaceOurs(groups, mine)
	if err != nil {
		return nil, fmt.Errorf("hooks.%s: %w", sessionEvent, err)
	}
	if string(v) == "[]" && len(groups) > 0 {
		hooks = hooks.without(sessionEvent)
	} else {
		hooks = hooks.set(sessionEvent, v)
	}
	if len(hooks) == 0 {
		return root.without("hooks").file()
	}
	compact, err := hooks.compact()
	if err != nil {
		return nil, err
	}
	return root.set("hooks", compact).file()
}

// handlerGroup gives the matcher group of one command handler, with the
// keys in the order of the docs.
func handlerGroup(cmd string) (json.RawMessage, error) {
	type handler struct {
		Type    string `json:"type"`
		Timeout int    `json:"timeout"`
		Command string `json:"command"`
	}
	type group struct {
		Hooks []handler `json:"hooks"`
	}
	return marshal(group{[]handler{{"command", hookTimeout, cmd}}})
}

// readTable reads the root object and its hooks object.
func readTable(cfg []byte) (root, hooks object, err error) {
	if root, err = parseObject(cfg); err != nil {
		return nil, nil, err
	}
	raw, ok := root.get("hooks")
	if !ok || string(raw) == "null" {
		return root, object{}, nil
	}
	if hooks, err = parseObject(raw); err != nil {
		return nil, nil, fmt.Errorf("hooks: %w", err)
	}
	return root, hooks, nil
}

// sessionGroups gives the matcher groups of hooks.SessionStart.
func sessionGroups(hooks object) ([]json.RawMessage, error) {
	raw, ok := hooks.get(sessionEvent)
	if !ok || string(raw) == "null" {
		return nil, nil
	}
	var groups []json.RawMessage
	if err := json.Unmarshal(raw, &groups); err != nil {
		return nil, fmt.Errorf("hooks.%s: %w", sessionEvent, err)
	}
	return groups, nil
}

// ourCommands gives the commands of toolbed in hooks.SessionStart.
func ourCommands(cfg []byte) ([]string, error) {
	_, hooks, err := readTable(cfg)
	if err != nil {
		return nil, err
	}
	groups, err := sessionGroups(hooks)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, g := range groups {
		hs, err := handlersOf(g)
		if err != nil {
			return nil, err
		}
		for _, h := range hs {
			if isOurs(h.command) {
				out = append(out, h.command)
			}
		}
	}
	return out, nil
}

func handlersOf(group json.RawMessage) ([]handlerRef, error) {
	g, err := parseObject(group)
	if err != nil {
		return nil, err
	}
	raw, ok := g.get("hooks")
	if !ok {
		return nil, nil
	}
	var list []json.RawMessage
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, err
	}
	out := make([]handlerRef, 0, len(list))
	for _, h := range list {
		var c struct {
			Command string `json:"command"`
		}
		_ = json.Unmarshal(h, &c) //nolint:errcheck // a handler with no command is not ours
		out = append(out, handlerRef{h, c.Command})
	}
	return out, nil
}

// replaceOurs takes the handlers of toolbed out of the groups. mine,
// when set, goes at the place of the first group with one of them, else at
// the end. A group of the user that also holds one keeps its other
// handlers.
func replaceOurs(groups []json.RawMessage, mine json.RawMessage) (json.RawMessage, error) {
	out := []json.RawMessage{}
	placed := false
	for _, g := range groups {
		handlers, err := handlersOf(g)
		if err != nil {
			return nil, err
		}
		var rest []json.RawMessage
		ours := false
		for _, h := range handlers {
			if isOurs(h.command) {
				ours = true
			} else {
				rest = append(rest, h.raw)
			}
		}
		if !ours {
			out = append(out, g)
			continue
		}
		if mine != nil && !placed {
			out = append(out, mine)
			placed = true
		}
		if len(rest) > 0 {
			obj, err := parseObject(g)
			if err != nil {
				return nil, err
			}
			list, err := marshal(rest)
			if err != nil {
				return nil, err
			}
			c, err := obj.set("hooks", list).compact()
			if err != nil {
				return nil, err
			}
			out = append(out, c)
		}
	}
	if mine != nil && !placed {
		out = append(out, mine)
	}
	return marshal(out)
}
