//go:build !windows

package harness

// DocumentsDir is empty: only Windows has the known folder.
func DocumentsDir() string { return "" }

// newRegistryUserPath is nil: only Windows has the registry.
func newRegistryUserPath(string) *UserPath { return nil }
