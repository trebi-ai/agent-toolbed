//go:build windows

// Command echoargs is the target of the shim tests. ECHO_MODE picks what
// it does: args (default) prints the raw command line after the program
// name; cat copies stdin to stdout; sleep writes its pid to ECHO_PID and
// waits; ctrlc waits for Ctrl+C or Ctrl+Break. ECHO_EXIT is the exit
// code. Called as "stub --no-run <name>", it is a fake agent-toolbed: it
// writes the sidecar <ECHO_BIN>\<name>.shim with itself as the target.
package main

import (
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

func main() {
	if len(os.Args) == 4 && os.Args[1] == "stub" && os.Args[2] == "--no-run" {
		exe, _ := os.Executable()
		side := filepath.Join(os.Getenv("ECHO_BIN"), os.Args[3]+".shim")
		if err := os.WriteFile(side, []byte("path = "+exe+"\r\n"), 0o600); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Fprintln(os.Stderr, "installed", os.Args[3])
		return
	}
	switch os.Getenv("ECHO_MODE") {
	case "cat":
		if _, err := io.Copy(os.Stdout, os.Stdin); err != nil {
			os.Exit(1)
		}
	case "sleep":
		_ = os.WriteFile(os.Getenv("ECHO_PID"), []byte(strconv.Itoa(os.Getpid())), 0o600)
		time.Sleep(time.Minute)
	case "ctrlc":
		c := make(chan os.Signal, 1)
		signal.Notify(c, os.Interrupt)
		_ = os.WriteFile(os.Getenv("ECHO_PID"), []byte(strconv.Itoa(os.Getpid())), 0o600)
		select {
		case <-c:
		case <-time.After(30 * time.Second):
			os.Exit(1)
		}
	default:
		line := windows.UTF16PtrToString(windows.GetCommandLine())
		if strings.HasPrefix(line, `"`) {
			line = line[strings.IndexByte(line[1:], '"')+2:]
		} else if i := strings.IndexAny(line, " \t"); i >= 0 {
			line = line[i:]
		} else {
			line = ""
		}
		fmt.Print(line)
	}
	code, _ := strconv.Atoi(os.Getenv("ECHO_EXIT"))
	os.Exit(code)
}
