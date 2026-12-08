//go:build !windows

package cli

import (
	"fmt"
	"os"
	"syscall"
)

// execProgram replaces this process with the program. It returns only on
// an error.
func execProgram(path string, argv []string) (int, error) {
	if err := syscall.Exec(path, argv, os.Environ()); err != nil {
		return ExitError, fmt.Errorf("run %s: %w", path, err)
	}
	return ExitOK, nil
}
