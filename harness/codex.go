package harness

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"github.com/trebi-ai/agent-toolbed/internal/fileedit"
)

// codexHook is a marked block at the end of config.toml of Codex. The block
// sets PATH for the shell tool of Codex: the PATH at the time of Add, with
// the bin folder at the end. Codex reads no PATH append, so the value can
// get old when the user changes the shell PATH.
type codexHook struct {
	config string
	path   string
	ed     *fileedit.Editor
	tested bool
}

const (
	// CodexTested becomes true when a live session shows that the entry
	// works. Until then Status gives untested and setup adds no entry.
	CodexTested = false
	// codexTable is the table that the block sets.
	codexTable = "shell_environment_policy.set"
)

// ErrManual means that the file already sets the table. The note of the
// status tells the line to add by hand.
var ErrManual = errors.New("hook: the file already sets " + codexTable + "; add the PATH line by hand")

// newCodex makes the target of config.toml in codexDir (~/.codex, or
// $CODEX_HOME). path is the PATH to set: the PATH of the user with the bin
// folder at the end. tested is CodexTested, except in a test.
func newCodex(codexDir, path string, ed *fileedit.Editor, tested bool) *codexHook {
	return &codexHook{config: filepath.Join(codexDir, "config.toml"), path: path, ed: ed, tested: tested}
}

func (c *codexHook) Name() string { return "codex" }

// Add writes the block at the end of the file, only when no other part of
// the file sets the table. Else it writes nothing and the note has the
// line to add by hand.
func (c *codexHook) Add(_ context.Context) (HookStatus, error) {
	body := c.body()
	ed, err := c.ed.Edit(c.config, func(cfg []byte) ([]byte, bool, error) {
		if _, broken := (fileedit.Block{}).Count(cfg); broken {
			return nil, false, ErrBroken
		}
		rest, _ := (fileedit.Block{}).Remove(cfg)
		if hasTable(rest) {
			return nil, false, ErrManual
		}
		out, changed := (fileedit.Block{}).Apply(cfg, body)
		var probe map[string]any
		if err := toml.Unmarshal(out, &probe); err != nil {
			return nil, false, fmt.Errorf("%w: %w", ErrManual, err)
		}
		return out, changed, nil
	})
	if errors.Is(err, ErrManual) {
		st := c.status(HookMissing)
		st.Note = "add by hand: [" + codexTable + "] " + strings.TrimSpace(c.line())
		return st, err
	}
	if err != nil {
		return c.status(HookMissing), err
	}
	st := c.status(c.installed())
	st.Changed, st.Backup = ed.Changed, ed.Backup
	return st, nil
}

// Remove removes the marked lines and nothing else.
func (c *codexHook) Remove(_ context.Context) (HookStatus, error) {
	if _, err := os.Stat(c.config); errors.Is(err, fs.ErrNotExist) {
		return c.status(HookMissing), nil
	}
	ed, err := c.ed.Edit(c.config, func(cfg []byte) ([]byte, bool, error) {
		out, changed := (fileedit.Block{}).Remove(cfg)
		return out, changed, nil
	})
	if err != nil {
		return c.status(HookInstalled), err
	}
	st := c.status(HookMissing)
	st.Changed, st.Backup = ed.Changed, ed.Backup
	return st, nil
}

// Status counts the blocks and compares the block with the one that Add
// writes.
func (c *codexHook) Status(_ context.Context) (HookStatus, error) {
	cfg, err := os.ReadFile(c.config)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return c.status(HookMissing), fmt.Errorf("read %s: %w", c.config, err)
	}
	n, broken := (fileedit.Block{}).Count(cfg)
	body, _ := (fileedit.Block{}).Body(cfg)
	switch {
	case broken:
		return c.status(HookBroken), nil
	case n == 0:
		return c.status(HookMissing), nil
	case n > 1:
		st := c.status(HookDuplicate)
		st.Note = fmt.Sprintf("%d toolbed blocks", n)
		return st, nil
	case body != c.body():
		st := c.status(HookOutdated)
		st.Note = "the PATH in the block differs from the PATH of this shell"
		return st, nil
	}
	return c.status(c.installed()), nil
}

func (c *codexHook) installed() HookState {
	if c.tested {
		return HookInstalled
	}
	return HookUntested
}

func (c *codexHook) status(s HookState) HookStatus {
	return HookStatus{Target: c.Name(), File: c.config, State: s}
}

func (c *codexHook) body() string { return "[" + codexTable + "]\n" + c.line() }

// line is the TOML line of PATH, with a new line.
func (c *codexHook) line() string {
	out, err := toml.Marshal(map[string]string{"PATH": c.path})
	if err != nil {
		return fmt.Sprintf("PATH = %q\n", c.path)
	}
	return string(out)
}

// hasTable is true when the TOML sets shell_environment_policy.set in any
// form. A file that does not parse counts as set, so no edit breaks it.
func hasTable(cfg []byte) bool {
	var doc map[string]any
	if err := toml.Unmarshal(cfg, &doc); err != nil {
		return true
	}
	policy, ok := doc["shell_environment_policy"].(map[string]any)
	if !ok {
		return doc["shell_environment_policy"] != nil
	}
	_, ok = policy["set"]
	return ok
}
