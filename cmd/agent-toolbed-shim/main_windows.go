//go:build windows

// Command agent-toolbed-shim is the shim executable of <home>\bin on
// Windows. Each bin\<name>.exe is a hard link to one copy of it. It reads
// bin\<name>.shim and runs the target with the raw command line of the
// caller, in a job object, so the target stops when the shim stops. For a
// stub (no target) it asks agent-toolbed to install the tool first.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/trebi-ai/agent-toolbed/internal/shimfile"
)

// exitNotFound is the exit code of a command that is not on this machine.
const exitNotFound = 127

func main() {
	os.Exit(run())
}

func run() int {
	exe, err := os.Executable()
	if err != nil {
		return fail("agent-toolbed: shim: %v", err)
	}
	name := strings.TrimSuffix(filepath.Base(exe), filepath.Ext(exe))
	side := strings.TrimSuffix(exe, filepath.Ext(exe)) + shimfile.Ext
	s, err := shimfile.Read(side)
	if err == nil && s.Target == "" {
		if code := install(name, s); code != 0 {
			return code
		}
		s, err = shimfile.Read(side)
	}
	if err != nil || s.Target == "" {
		return fail("agent-toolbed: shim %s has no target; run agent-toolbed doctor --fix", name)
	}
	code, err := start(s.Target, s.Args, tail(windows.UTF16PtrToString(windows.GetCommandLine())))
	if err != nil {
		return fail("agent-toolbed: shim %s: %v", name, err)
	}
	return code
}

// install runs `<toolbed> <stub> --no-run <name>`: it installs the tool and
// writes the target into the sidecar. Its output goes to stderr, so the
// stdout of the tool stays clean.
func install(name string, s shimfile.Sidecar) int {
	prog := s.Toolbed
	if prog == "" {
		prog = "agent-toolbed"
	}
	stub := s.Stub
	if stub == "" {
		stub = "stub"
	}
	cmd := exec.CommandContext(context.Background(), prog, stub, "--no-run", name)
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	err := cmd.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	if err != nil {
		return fail("agent-toolbed: shim %s: %v", name, err)
	}
	return 0
}

// start runs target with the command line "<target> <args><tail>" and
// gives its exit code. The child starts suspended, goes into a job that
// kills it when the shim ends, then runs. The processes that the child
// starts leave the job, so a program that starts a server keeps it.
func start(target, args, rest string) (int, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, fmt.Errorf("job: %w", err)
	}
	defer windows.CloseHandle(job) //nolint:errcheck // the exit closes it too
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | windows.JOB_OBJECT_LIMIT_SILENT_BREAKAWAY_OK
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		return 0, fmt.Errorf("job: %w", err)
	}
	line := syscall.EscapeArg(target)
	if args != "" {
		line += " " + args
	}
	cmd := exec.CommandContext(context.Background(), target)
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: line + rest, CreationFlags: windows.CREATE_SUSPENDED}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	// The console sends Ctrl+C to the shim and the child. The shim waits
	// for the child and takes the exit code of the child.
	signal.Notify(make(chan os.Signal, 1), os.Interrupt, syscall.SIGTERM)
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	if err := resume(job, cmd.Process.Pid); err != nil {
		_ = cmd.Process.Kill() // the resume error wins
		return 0, err
	}
	err = cmd.Wait()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode(), nil
	}
	return 0, err
}

// resume puts the suspended process into the job and lets it run.
func resume(job windows.Handle, pid int) error {
	h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE|windows.PROCESS_SUSPEND_RESUME, false, uint32(pid))
	if err != nil {
		return fmt.Errorf("open child: %w", err)
	}
	defer windows.CloseHandle(h) //nolint:errcheck // a close error changes nothing
	if err := windows.AssignProcessToJobObject(job, h); err != nil {
		return fmt.Errorf("job: %w", err)
	}
	r, _, _ := windows.NewLazySystemDLL("ntdll.dll").NewProc("NtResumeProcess").Call(uintptr(h))
	if r != 0 {
		return fmt.Errorf("resume child: NTSTATUS %#x", r)
	}
	return nil
}

// tail gives the command line after the program name, with its leading
// space, as Windows splits argv[0]: up to the closing quote, else up to
// the first space or tab.
func tail(line string) string {
	if strings.HasPrefix(line, `"`) {
		if i := strings.IndexByte(line[1:], '"'); i >= 0 {
			return line[i+2:]
		}
		return ""
	}
	if i := strings.IndexAny(line, " \t"); i >= 0 {
		return line[i:]
	}
	return ""
}

func fail(format string, args ...any) int {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	return exitNotFound
}
