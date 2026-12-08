//go:build windows

package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
)

// execProgram runs the program as a child and gives its exit code, because
// Windows cannot replace a process.
func execProgram(path string, argv, env []string) (int, error) {
	cmd := exec.CommandContext(context.Background(), path, argv[1:]...)
	cmd.Env = mergeEnv(os.Environ(), env)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	err := cmd.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode(), nil
	}
	if err != nil {
		return ExitError, fmt.Errorf("run %s: %w", path, err)
	}
	return ExitOK, nil
}
