//go:build !windows

package toolbed

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// stubMarker starts each stub. The number is the format of the stub.
const stubMarker = "#!/bin/sh\n# agent-toolbed stub 1 tool="

func (b Bin) entries() ([]BinEntry, error) {
	des, err := os.ReadDir(b.dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", b.dir, err)
	}
	var out []BinEntry
	for _, de := range des {
		if strings.HasPrefix(de.Name(), ".") || de.IsDir() {
			continue
		}
		p := filepath.Join(b.dir, de.Name())
		e := BinEntry{Command: de.Name()}
		if de.Type()&os.ModeSymlink != 0 {
			if e.Target, err = os.Readlink(p); err != nil {
				return nil, fmt.Errorf("read %s: %w", p, err)
			}
		} else if tool, ok := stubTool(p); ok {
			e.Stub, e.Tool = true, tool
		}
		out = append(out, e)
	}
	return out, nil
}

// link writes the link under a temporary name and renames it.
func (b Bin) link(command, target string) error {
	if err := os.MkdirAll(b.dir, 0o700); err != nil {
		return fmt.Errorf("make %s: %w", b.dir, err)
	}
	tmp := filepath.Join(b.dir, fmt.Sprintf(".%s.%d.%d", command, os.Getpid(), time.Now().UnixNano()))
	if err := os.Symlink(target, tmp); err != nil {
		return fmt.Errorf("link %s: %w", command, err)
	}
	if err := os.Rename(tmp, filepath.Join(b.dir, command)); err != nil {
		_ = os.Remove(tmp) // the rename error wins
		return fmt.Errorf("link %s: %w", command, err)
	}
	return nil
}

func (b Bin) stub(command, tool string) error {
	return writeFileMode(filepath.Join(b.dir, command), b.stubText(command, tool), 0o755)
}

func (b Bin) remove(command string) error {
	if err := os.Remove(filepath.Join(b.dir, command)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove %s: %w", command, err)
	}
	return nil
}

// target gives the file that the link of command points to.
func (b Bin) target(command string) (string, bool) {
	t, err := os.Readlink(filepath.Join(b.dir, command))
	return t, err == nil
}

// file gives the file of a command in bin.
func (b Bin) file(command string) string { return filepath.Join(b.dir, command) }

// prepare has nothing to do on unix.
func (b Bin) prepare() {}

// stubText runs self, else agent-toolbed from PATH when self is gone.
func (b Bin) stubText(command, tool string) []byte {
	var s bytes.Buffer
	s.WriteString(stubMarker + tool + "\n")
	call := "stub " + shellQuote(command) + ` -- "$@"`
	if len(b.self) > 0 {
		words := make([]string, len(b.self))
		for i, w := range b.self {
			words[i] = shellQuote(w)
		}
		fmt.Fprintf(&s, "if [ -x %s ]; then exec %s %s; fi\n", words[0], strings.Join(words, " "), call)
	}
	fmt.Fprintf(&s, "exec %s %s\n", SelfCommand, call)
	return s.Bytes()
}

// stubTool reads the tool of a stub file.
func stubTool(p string) (string, bool) {
	f, err := os.Open(p)
	if err != nil {
		return "", false
	}
	defer f.Close()
	head := make([]byte, 256)
	n, _ := io.ReadFull(f, head) // a short file is fine
	s := string(head[:n])
	if !strings.HasPrefix(s, stubMarker) {
		return "", false
	}
	tool, _, _ := strings.Cut(s[len(stubMarker):], "\n")
	return tool, true
}

// shellQuote quotes a word for sh.
func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
