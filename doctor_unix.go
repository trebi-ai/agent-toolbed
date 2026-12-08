//go:build !windows

package toolbed

// platformChecks is empty: a link on unix needs no shim.
func (b *Bed) platformChecks() []Check { return nil }
