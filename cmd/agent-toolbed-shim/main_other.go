//go:build !windows

// Command agent-toolbed-shim is the shim executable of <home>\bin on
// Windows. On other systems, <home>/bin holds symlinks, so it only exits.
package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "agent-toolbed-shim: Windows only")
	os.Exit(2)
}
