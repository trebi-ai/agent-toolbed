//go:build !windows

package fileedit

// noLink is false: each system other than Windows makes a file link with no
// right.
func noLink(error) bool { return false }
