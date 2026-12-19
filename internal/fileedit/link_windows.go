//go:build windows

package fileedit

import (
	"errors"

	"golang.org/x/sys/windows"
)

// noLink is true when the system refuses a file link because the user has
// no right to make one.
func noLink(err error) bool { return errors.Is(err, windows.ERROR_PRIVILEGE_NOT_HELD) }
