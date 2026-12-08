package hook

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	toolbed "github.com/trebi-ai/agent-toolbed"
)

// SessionInput is the part of the SessionStart payload that the hook reads.
type SessionInput struct {
	Cwd       string `json:"cwd"`
	SessionID string `json:"session_id"`
}

// SessionOptions configures Session. EnvFile is the value of
// $CLAUDE_ENV_FILE. Bin is the folder that goes last on PATH. Name is the
// command line of the CLI. Timeout limits the notices; zero is 3 s.
type SessionOptions struct {
	EnvFile string
	Bin     string
	Name    string
	Timeout time.Duration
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

// Session is the SessionStart hook of Claude Code. It appends the PATH
// line to EnvFile once, then writes the session context to out: one line
// for each open version mismatch, and the skills line. b can be nil when
// the bed does not open; then only the PATH line and the skills line go
// out. The caller exits 0 on an error, so a fault never blocks a session.
func Session(ctx context.Context, b *toolbed.Bed, out io.Writer, o SessionOptions) error {
	var errs []error
	if o.EnvFile != "" {
		errs = append(errs, appendLine(o.EnvFile, EnvLine(o.Bin)))
	}
	if b != nil {
		timeout := o.Timeout
		if timeout == 0 {
			timeout = 3 * time.Second
		}
		nctx, cancel := context.WithTimeout(ctx, timeout)
		ns, err := b.Notices(nctx, toolbed.NoticeOptions{})
		cancel()
		errs = append(errs, err)
		for _, n := range ns {
			fmt.Fprintln(out, n.Text)
		}
	}
	_, err := fmt.Fprintf(out, "For a missing or changed tool, run `%s skills`.\n", o.Name)
	return errors.Join(append(errs, err)...)
}

// appendLine adds line to the file, unless the file has it already.
func appendLine(path, line string) error {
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
