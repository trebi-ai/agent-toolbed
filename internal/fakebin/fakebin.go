// Package fakebin isolates tests from the machine. Main gives each test
// binary a temporary HOME, a temporary home of the tool and an empty PATH.
// Dir makes fake manager programs, so a test never runs a real manager.
package fakebin

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Dir is a folder of fake programs for one test.
type Dir struct {
	t   testing.TB
	dir string
}

// envDispatch names the one script that each fake program links to. Some
// systems check each new program file at its first run, which is slow, so
// the tests make one file and many links.
const envDispatch = "FAKEBIN_DISPATCH"

// dispatch runs the body file of the link name. It uses only shell
// builtins, because PATH holds only the fake programs.
const dispatch = `#!/bin/sh
FAKE_DIR=${0%/*}
. "$FAKE_DIR/.body/${0##*/}"
`

// Main runs the tests of a package with a temporary HOME,
// AGENT_TOOLBED_HOME and an empty PATH.
func Main(m *testing.M) {
	fail := func(err error) {
		fmt.Fprintln(os.Stderr, "fakebin:", err)
		os.Exit(2)
	}
	tmp, err := os.MkdirTemp("", "agent-toolbed-test-")
	if err != nil {
		fail(err)
	}
	empty := filepath.Join(tmp, "empty-path")
	for _, d := range []string{filepath.Join(tmp, "home"), empty} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			fail(err)
		}
	}
	script := filepath.Join(tmp, "dispatch")
	if err := os.WriteFile(script, []byte(dispatch), 0o755); err != nil {
		fail(err)
	}
	for k, v := range map[string]string{
		"HOME": filepath.Join(tmp, "home"), "USERPROFILE": filepath.Join(tmp, "home"),
		"AGENT_TOOLBED_HOME": filepath.Join(tmp, "home", ".agent-toolbed"), "PATH": empty,
		envDispatch: script,
	} {
		if err := os.Setenv(k, v); err != nil {
			fail(err)
		}
	}
	code := m.Run()
	_ = os.RemoveAll(tmp) // a temporary folder
	os.Exit(code)
}

// New makes an empty folder of fake programs. The programs are sh scripts,
// so the test skips on Windows.
func New(t testing.TB) *Dir {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake programs are sh scripts")
	}
	if os.Getenv(envDispatch) == "" {
		t.Fatal("fakebin: call fakebin.Main in TestMain")
	}
	d := &Dir{t: t, dir: t.TempDir()}
	if err := os.MkdirAll(filepath.Join(d.dir, ".body"), 0o700); err != nil {
		t.Fatal(err)
	}
	return d
}

// Path is the folder. Put it on the PATH of the code under test.
func (d *Dir) Path() string { return d.dir }

// Program makes a program with an sh body. The body can use $FAKE_DIR, the
// folder of the fake programs, and the files that File writes there. Use
// only shell builtins and absolute paths, such as /bin/cat.
func (d *Dir) Program(name, body string) {
	d.t.Helper()
	if err := os.WriteFile(filepath.Join(d.dir, ".body", name), []byte(body+"\n"), 0o600); err != nil {
		d.t.Fatal(err)
	}
	link := filepath.Join(d.dir, name)
	if _, err := os.Lstat(link); err == nil {
		return
	}
	if err := os.Symlink(os.Getenv(envDispatch), link); err != nil {
		d.t.Fatal(err)
	}
}

// File writes a file of output for a program, under .out/<name>. A body
// prints it with: /bin/cat "$FAKE_DIR/.out/<name>".
func (d *Dir) File(name, text string) {
	d.t.Helper()
	p := filepath.Join(d.dir, ".out", name)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		d.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(strings.TrimPrefix(text, "\n")), 0o600); err != nil {
		d.t.Fatal(err)
	}
}
