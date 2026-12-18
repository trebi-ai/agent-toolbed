package harness

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

// SessionInput is the part of the SessionStart payload that the hook reads.
type SessionInput struct {
	Cwd       string `json:"cwd"`
	SessionID string `json:"session_id"`
}

// maxPayload is the most bytes of the payload that the hook reads.
const maxPayload = 64 << 10

// ReadSessionInput reads the payload of the hook from stdin.
func ReadSessionInput(r io.Reader) (SessionInput, error) {
	var in SessionInput
	data, err := io.ReadAll(io.LimitReader(r, maxPayload))
	if err != nil {
		return in, fmt.Errorf("read the hook payload: %w", err)
	}
	if err := json.Unmarshal(data, &in); err != nil {
		return in, fmt.Errorf("read the hook payload: %w", err)
	}
	return in, nil
}

// EnvLine is the line for $CLAUDE_ENV_FILE: PATH with bin at the end.
func EnvLine(bin string) string {
	return `export PATH="$PATH:` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "$", `\$`, "`", "\\`").Replace(bin) + `"`
}

// AppendEnvLine adds line to the file, unless the file has it already.
func AppendEnvLine(path, line string) error {
	old, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read %s: %w", path, err)
	}
	if bytes.Contains(old, []byte(line+"\n")) {
		return nil
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	if len(old) > 0 && !bytes.HasSuffix(old, []byte("\n")) {
		line = "\n" + line
	}
	_, err = f.WriteString(line + "\n")
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}
