//go:build !windows

// Command toolbed-shim is the shim executable of <home>\bin on
// Windows. On other systems, <home>/bin holds symlinks, so it only exits.
package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "toolbed-shim: Windows only")
	os.Exit(2)
}
