package sessionlog

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"time"
)

// claudeLog reads Claude Code logs: <root>/<project>/<session>.jsonl and
// the sub-agent logs <root>/<project>/<session>/subagents/*.jsonl.
type claudeLog struct{}

// claudeLine holds the fields of one log line that a call needs.
type claudeLine struct {
	Type       string    `json:"type"`
	Cwd        string    `json:"cwd"`
	SessionID  string    `json:"sessionId"`
	Entrypoint string    `json:"entrypoint"`
	Timestamp  time.Time `json:"timestamp"`
	Message    struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

// claudeItem is one item of message.content.
type claudeItem struct {
	Type  string `json:"type"`
	Name  string `json:"name"`
	Input struct {
		Command string `json:"command"`
	} `json:"input"`
}

func (claudeLog) files(root Root) ([]string, error) {
	var out []string
	for _, g := range []string{filepath.Join(root.Path, "*", "*.jsonl"), filepath.Join(root.Path, "*", "*", "subagents", "*.jsonl")} {
		m, err := filepath.Glob(g)
		if err != nil {
			return nil, fmt.Errorf("list %s: %w", root.Path, err)
		}
		out = append(out, m...)
	}
	return out, nil
}

// read decodes only a line that holds a Bash tool use of an assistant
// message. Other line types also hold these bytes, so the type decides.
func (claudeLog) read(ctx context.Context, path string, fn func(Call)) (int, error) {
	bad := 0
	err := readLines(ctx, path, func(line []byte) {
		if !bytes.Contains(line, []byte(`"name":"Bash"`)) || !bytes.Contains(line, []byte(`"type":"assistant"`)) {
			return
		}
		var l claudeLine
		if err := json.Unmarshal(line, &l); err != nil {
			bad++
			return
		}
		if l.Type != "assistant" || !bytes.HasPrefix(l.Message.Content, []byte("[")) {
			return
		}
		var items []claudeItem
		if err := json.Unmarshal(l.Message.Content, &items); err != nil {
			bad++
			return
		}
		for _, it := range items {
			if it.Type == "tool_use" && it.Name == "Bash" && it.Input.Command != "" {
				fn(Call{Session: l.SessionID, Origin: l.Entrypoint, Dir: l.Cwd, Time: l.Timestamp, Script: Script(it.Input.Command)})
			}
		}
	})
	return bad, err
}
