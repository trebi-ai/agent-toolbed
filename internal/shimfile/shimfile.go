// Package shimfile reads and writes the sidecar of a shim executable on
// Windows: bin\<name>.shim next to bin\<name>.exe. The format is the scoop
// .shim format (key = value lines), so a scoop shim reads it too.
package shimfile

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Sidecar tells a shim what to run. Target is the absolute path of the
// real program; it is empty for a stub. Args is a raw command line text
// that goes before the arguments of the user. Tool is the tool name.
// Toolbed is the program that installs a stub tool, and Stub is its hidden
// command.
type Sidecar struct {
	Target  string
	Args    string
	Tool    string
	Toolbed string
	Stub    string
}

// Ext is the file name end of a sidecar.
const Ext = ".shim"

var ErrBadSidecar = errors.New("bad shim file")

// Read reads a sidecar. Values can have double quotes around them, as
// scoop writes them. A key that it does not know is skipped.
func Read(path string) (Sidecar, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Sidecar{}, fmt.Errorf("read %s: %w", path, err)
	}
	var s Sidecar
	sc := bufio.NewScanner(bytes.NewReader(data))
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			return Sidecar{}, fmt.Errorf("%w: %s:%d: no =", ErrBadSidecar, path, n)
		}
		v = strings.TrimSpace(v)
		if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
			v = v[1 : len(v)-1]
		}
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "path":
			s.Target = v
		case "args":
			s.Args = v
		case "tool":
			s.Tool = v
		case "toolbed":
			s.Toolbed = v
		case "stub":
			s.Stub = v
		}
	}
	if s.Target != "" && !IsAbs(s.Target) {
		return Sidecar{}, fmt.Errorf("%w: %s: path %q is not absolute", ErrBadSidecar, path, s.Target)
	}
	return s, nil
}

// Bytes gives the file text: one line for each key with a value, in a
// fixed order, with CRLF line ends.
func (s Sidecar) Bytes() []byte {
	var b bytes.Buffer
	for _, kv := range [][2]string{{"path", s.Target}, {"args", s.Args}, {"tool", s.Tool}, {"toolbed", s.Toolbed}, {"stub", s.Stub}} {
		if kv[1] != "" {
			b.WriteString(kv[0] + " = " + kv[1] + "\r\n")
		}
	}
	return b.Bytes()
}

// Write writes the sidecar through <path>.tmp and a rename, so a running
// shim never reads half a file. A shim that reads the old file at the same
// time can make the rename fail for a moment, so it tries again.
func (s Sidecar) Write(path string) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, s.Bytes(), 0o600); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	var err error
	for range 20 {
		if err = os.Rename(tmp, path); err == nil {
			return nil
		}
		time.Sleep(10 * time.Millisecond)
	}
	_ = os.Remove(tmp) // the rename error wins
	return fmt.Errorf("write %s: %w", path, err)
}

// IsAbs is true for an absolute path of this system or of Windows
// (C:\x, C:/x, \\server\share), so a sidecar reads the same on each system.
func IsAbs(p string) bool {
	if filepath.IsAbs(p) || strings.HasPrefix(p, `\\`) {
		return true
	}
	return len(p) >= 3 && p[1] == ':' && (p[2] == '\\' || p[2] == '/') &&
		((p[0] >= 'a' && p[0] <= 'z') || (p[0] >= 'A' && p[0] <= 'Z'))
}
