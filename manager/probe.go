package manager

import (
	"debug/buildinfo"
	"strings"
)

// goBuildInfo reads the main package and the module version of a Go binary
// with no command. The source is go:<main package>@<version>, the argument
// of go install.
func goBuildInfo(path string) (Package, bool) {
	bi, err := buildinfo.ReadFile(path)
	if err != nil || bi.Path == "" {
		return Package{}, false
	}
	pk := Package{Manager: "go", Name: bi.Path}
	if v := bi.Main.Version; v != "" && v != "(devel)" {
		pk.Version = strings.TrimPrefix(v, "v")
		pk.Source = "go:" + bi.Path + "@" + v
	}
	return pk, true
}
