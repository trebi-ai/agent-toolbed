//go:build windows && windows_shim

package main

import (
	"bytes"
	"crypto/rand"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// fixture is a bin folder with the shim, its link echo.exe and the
// target echoargs.exe.
type fixture struct {
	bin, echo, target string
}

var builds struct { //nolint:gochecknoglobals // one build for all tests
	once             sync.Once
	shim, echo, errs string
}

func build(t testing.TB) (string, string) {
	t.Helper()
	builds.once.Do(func() {
		dir, err := os.MkdirTemp("", "shim-build-")
		if err != nil {
			builds.errs = err.Error()
			return
		}
		builds.shim, builds.echo = filepath.Join(dir, "shim.exe"), filepath.Join(dir, "echoargs.exe")
		for out, pkg := range map[string]string{builds.shim: ".", builds.echo: "./testdata/echoargs"} {
			if b, err := exec.Command("go", "build", "-o", out, pkg).CombinedOutput(); err != nil {
				builds.errs += string(b)
			}
		}
	})
	if builds.errs != "" {
		t.Fatal(builds.errs)
	}
	return builds.shim, builds.echo
}

func newFixture(t testing.TB) fixture {
	t.Helper()
	shim, echo := build(t)
	dir := t.TempDir()
	f := fixture{bin: filepath.Join(dir, "bin"), target: filepath.Join(dir, "tools", "echoargs.exe")}
	f.echo = filepath.Join(f.bin, "echo.exe")
	for _, d := range []string{filepath.Join(f.bin, ".shim"), filepath.Dir(f.target)} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	copyFile(t, shim, filepath.Join(f.bin, ".shim", "shim.exe"))
	copyFile(t, echo, f.target)
	if err := os.Link(filepath.Join(f.bin, ".shim", "shim.exe"), f.echo); err != nil {
		t.Fatalf("hard link as a normal user: %v", err)
	}
	f.sidecar(t, "path = "+f.target+"\r\n")
	return f
}

func (f fixture) sidecar(t testing.TB, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.bin, "echo.shim"), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// cmd runs echo.exe with the raw command line tail rest.
func (f fixture) cmd(rest string, env ...string) *exec.Cmd {
	c := exec.Command(f.echo)
	c.SysProcAttr = &syscall.SysProcAttr{CmdLine: syscall.EscapeArg(f.echo) + rest}
	c.Env = append(os.Environ(), env...)
	return c
}

func copyFile(t testing.TB, src, dst string) {
	t.Helper()
	b, err := os.ReadFile(src)
	if err == nil {
		err = os.WriteFile(dst, b, 0o700)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func exitCode(err error) int {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	if err != nil {
		return -1
	}
	return 0
}

func TestShimArgs(t *testing.T) {
	f := newFixture(t)
	for _, rest := range []string{` "a b" c\"d e\\`, ``, ` --version`, "\t\"x y\"  'z'", ` é "ü ö"`} {
		out, err := f.cmd(rest).Output()
		if err != nil {
			t.Fatalf("%q: %v", rest, err)
		}
		if string(out) != rest {
			t.Errorf("tail %q reached the child as %q", rest, out)
		}
	}
}

func TestShimExitCode(t *testing.T) {
	f := newFixture(t)
	for _, code := range []int{0, 3, 258} {
		err := f.cmd("", "ECHO_EXIT="+strconv.Itoa(code)).Run()
		if got := exitCode(err); got != code {
			t.Errorf("exit %d came back as %d (%v)", code, got, err)
		}
	}
}

func TestShimStdio(t *testing.T) {
	f := newFixture(t)
	in := make([]byte, 10<<20)
	if _, err := rand.Read(in); err != nil {
		t.Fatal(err)
	}
	c := f.cmd("", "ECHO_MODE=cat")
	c.Stdin = bytes.NewReader(in)
	out, err := c.Output()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(in, out) {
		t.Fatalf("10 MB through the shim: got %d bytes, not the same", len(out))
	}
}

func TestShimKillStopsChild(t *testing.T) {
	f := newFixture(t)
	pidFile := filepath.Join(t.TempDir(), "pid")
	c := f.cmd("", "ECHO_MODE=sleep", "ECHO_PID="+pidFile)
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	pid := waitPid(t, pidFile)
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	if err := c.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = c.Wait()
	if ev, _ := windows.WaitForSingleObject(h, 2000); ev != windows.WAIT_OBJECT_0 {
		t.Fatalf("the child %d still runs 2 s after the shim was killed", pid)
	}
}

func TestShimCtrlC(t *testing.T) {
	f := newFixture(t)
	pidFile := filepath.Join(t.TempDir(), "pid")
	c := f.cmd("", "ECHO_MODE=ctrlc", "ECHO_PID="+pidFile, "ECHO_EXIT=42")
	c.SysProcAttr.CreationFlags = windows.CREATE_NEW_PROCESS_GROUP
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	waitPid(t, pidFile)
	if err := windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, uint32(c.Process.Pid)); err != nil {
		_ = c.Process.Kill()
		t.Skipf("no console for a ctrl event: %v", err)
	}
	if got := exitCode(c.Wait()); got != 42 {
		t.Fatalf("after Ctrl+Break the shim gave %d, want the exit code 42 of the child", got)
	}
}

func TestShimStubInstalls(t *testing.T) {
	f := newFixture(t)
	f.sidecar(t, "tool = echo\r\ntoolbed = "+f.target+"\r\nstub = stub\r\n")
	c := f.cmd(` "a b"`, "ECHO_BIN="+f.bin)
	var stderr bytes.Buffer
	c.Stderr = &stderr
	out, err := c.Output()
	if err != nil {
		t.Fatalf("%v: %s", err, stderr.String())
	}
	if string(out) != ` "a b"` || !strings.Contains(stderr.String(), "installed echo") {
		t.Fatalf("stdout %q, stderr %q", out, stderr.String())
	}
}

func TestShimNoSidecar(t *testing.T) {
	f := newFixture(t)
	if err := os.Remove(filepath.Join(f.bin, "echo.shim")); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	c := f.cmd("")
	c.Stderr = &stderr
	if got := exitCode(c.Run()); got != 127 {
		t.Fatalf("exit %d, want 127", got)
	}
	if lines := strings.Split(strings.TrimSpace(stderr.String()), "\n"); len(lines) != 1 || !strings.Contains(lines[0], "doctor --fix") {
		t.Fatalf("stderr %q", stderr.String())
	}
}

// TestShimStartCost logs the median start time of the shim and of a
// direct start, over 50 runs each.
func TestShimStartCost(t *testing.T) {
	f := newFixture(t)
	median := func(c func() *exec.Cmd) time.Duration {
		var ds []time.Duration
		for range 50 {
			start := time.Now()
			if err := c().Run(); err != nil {
				t.Fatal(err)
			}
			ds = append(ds, time.Since(start))
		}
		slices.Sort(ds)
		return ds[len(ds)/2]
	}
	shim := median(func() *exec.Cmd { return f.cmd(" --version") })
	direct := median(func() *exec.Cmd { return exec.Command(f.target, "--version") })
	t.Logf("median start: shim %v, direct %v, cost %v", shim, direct, shim-direct)
}

func BenchmarkShimStart(b *testing.B) {
	f := newFixture(b)
	for b.Loop() {
		if err := f.cmd(" --version").Run(); err != nil {
			b.Fatal(err)
		}
	}
}

func waitPid(t *testing.T, file string) int {
	t.Helper()
	for range 200 {
		if b, err := os.ReadFile(file); err == nil && len(b) > 0 {
			pid, _ := strconv.Atoi(string(b))
			return pid
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("the child wrote no pid")
	return 0
}
