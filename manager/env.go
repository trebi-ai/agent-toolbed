package manager

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Env is the machine that the managers run on. The caller gives it: the
// package reads no env var by itself.
type Env struct {
	// Home is the home folder of the user, for "~" and {home}.
	Home string
	// Path is the PATH of the caller. Commands run only from it.
	Path []string
	// GOOS picks the manager files of this system.
	GOOS string
	// Getenv reads the env vars that the vars of a file name. Nil reads none.
	Getenv func(string) string
}

// errNoProgram means that the program of a command is not on Path.
var errNoProgram = errors.New("manager: program not found")

// LookPath finds a program on Path. It gives the first file with that name
// that can run.
func (e Env) LookPath(name string) (string, error) {
	if filepath.IsAbs(name) {
		if executable(name) {
			return name, nil
		}
		return "", fmt.Errorf("%w: %s", errNoProgram, name)
	}
	for _, dir := range e.Path {
		if dir == "" {
			continue
		}
		for _, ext := range e.exts() {
			p := filepath.Join(dir, name+ext)
			if executable(p) {
				return p, nil
			}
		}
	}
	return "", fmt.Errorf("%w: %s", errNoProgram, name)
}

// FindAll gives each file named name on Path that can run, in PATH order,
// except in the folders of skip.
func (e Env) FindAll(name string, skip ...string) []string {
	var out []string
	seen := map[string]bool{}
	for _, dir := range e.Path {
		if dir == "" || seen[dir] || containsPath(skip, dir) {
			continue
		}
		seen[dir] = true
		for _, ext := range e.exts() {
			p := filepath.Join(dir, name+ext)
			if executable(p) {
				out = append(out, p)
				break
			}
		}
	}
	return out
}

func (e Env) getenv(k string) string {
	if e.Getenv == nil {
		return ""
	}
	return e.Getenv(k)
}

// exts gives the file name ends of a program.
func (e Env) exts() []string {
	if e.GOOS == "windows" {
		return []string{".exe", ".cmd", ".bat", ""}
	}
	return []string{""}
}

// run runs argv with a timeout and gives its stdout. The child gets the
// PATH and the HOME of Env.
func (e Env) run(ctx context.Context, timeout time.Duration, argv []string) ([]byte, error) {
	prog, err := e.LookPath(argv[0])
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, prog, argv[1:]...)
	cmd.Env = append(os.Environ(), "PATH="+strings.Join(e.Path, string(os.PathListSeparator)))
	if e.Home != "" {
		cmd.Env = append(cmd.Env, "HOME="+e.Home)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		line, _, _ := strings.Cut(strings.TrimSpace(stderr.String()), "\n")
		if line != "" {
			return stdout.Bytes(), fmt.Errorf("%s: %w: %s", strings.Join(argv, " "), err, line)
		}
		return stdout.Bytes(), fmt.Errorf("%s: %w", strings.Join(argv, " "), err)
	}
	return stdout.Bytes(), nil
}

func executable(p string) bool {
	st, err := os.Stat(p)
	if err != nil || st.IsDir() {
		return false
	}
	return runtime.GOOS == "windows" || st.Mode()&0o111 != 0
}

func containsPath(list []string, p string) bool {
	for _, l := range list {
		if l != "" && filepath.Clean(l) == filepath.Clean(p) {
			return true
		}
	}
	return false
}
