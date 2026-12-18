//go:build windows

package harness

import "golang.org/x/sys/windows"

// DocumentsDir gives the known folder Documents. OneDrive can move it, so
// %USERPROFILE%\Documents can be wrong.
func DocumentsDir() string {
	p, err := windows.KnownFolderPath(windows.FOLDERID_Documents, 0)
	if err != nil {
		return ""
	}
	return p
}

// newRegistryUserPath gives the UserPath of HKCU\Environment.
func newRegistryUserPath(backups string) *UserPath { return NewRegistryUserPath(backups) }
