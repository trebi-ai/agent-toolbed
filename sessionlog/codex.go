package sessionlog

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"time"
)

// codexLog reads Codex logs: <root>/YYYY/MM/DD/rollout-*.jsonl.
type codexLog struct{}

// codexLine is one log line. The payload depends on the type.
type codexLine struct {
	Timestamp time.Time       `json:"timestamp"`
	Type      string          `json:"type"`
	Payload   json.RawMessage `json:"payload"`
}

// codexPayload holds the payload fields of session_meta, turn_context and
// a function_call response item.
type codexPayload struct {
	ID         string `json:"id"`
	SessionID  string `json:"session_id"`
	Cwd        string `json:"cwd"`
	Originator string `json:"originator"`
	Type       string `json:"type"`
	Name       string `json:"name"`
	Arguments  string `json:"arguments"`
}

// codexArgs are the arguments of exec_command (cmd) and of the older shell
// call (command).
type codexArgs struct {
	Cmd     json.RawMessage `json:"cmd"`
	Command json.RawMessage `json:"command"`
	Workdir string          `json:"workdir"`
}

// codexFile is the state of one file while it reads.
type codexFile struct {
	session string
	origin  string
	dir     string
}

func (codexLog) files(root Root) ([]string, error) {
	var out []string
	err := filepath.WalkDir(root.Path, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasSuffix(p, ".jsonl") {
			out = append(out, p)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("list %s: %w", root.Path, err)
	}
	return out, nil
}

// read keeps the session, the origin and the work folder of the file. A
// workdir argument wins over the work folder for its call. write_stdin
// sends input to a running call, so it is no call.
func (codexLog) read(ctx context.Context, path string, fn func(Call)) (int, error) {
	bad := 0
	st := codexFile{session: path}
	err := readLines(ctx, path, func(line []byte) {
		if !bytes.Contains(line, []byte(`"type":"function_call"`)) && !bytes.Contains(line, []byte(`"session_meta"`)) &&
			!bytes.Contains(line, []byte(`"turn_context"`)) {
			return
		}
		var l codexLine
		var p codexPayload
		if json.Unmarshal(line, &l) != nil || json.Unmarshal(l.Payload, &p) != nil {
			bad++
			return
		}
		switch {
		case l.Type == "session_meta":
			st.session = firstOf(p.ID, p.SessionID, st.session)
			st.origin, st.dir = p.Originator, firstOf(p.Cwd, st.dir)
		case l.Type == "turn_context":
			st.dir = firstOf(p.Cwd, st.dir)
		case l.Type == "response_item" && p.Type == "function_call" && (p.Name == "exec_command" || p.Name == "shell"):
			var a codexArgs
			if err := json.Unmarshal([]byte(p.Arguments), &a); err != nil {
				bad++
				return
			}
			raw := a.Cmd
			if p.Name == "shell" {
				raw = a.Command
			}
			if s := codexScript(raw); s != "" {
				fn(Call{Session: st.session, Origin: st.origin, Dir: firstOf(a.Workdir, st.dir), Time: l.Timestamp, Script: s})
			}
		}
	})
	return bad, err
}

// codexScript gives the script of a command: a string as it is, or an argv.
// The argv [sh|bash|zsh, -c|-lc, X] gives X; another argv gives its words
// joined with spaces.
func codexScript(raw json.RawMessage) Script {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return Script(s)
	}
	var argv []string
	if json.Unmarshal(raw, &argv) != nil {
		return ""
	}
	if len(argv) == 3 && (argv[1] == "-c" || argv[1] == "-lc") {
		switch filepath.Base(argv[0]) {
		case "sh", "bash", "zsh":
			return Script(argv[2])
		}
	}
	return Script(strings.Join(argv, " "))
}

// firstOf gives the first value that is not empty.
func firstOf(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
