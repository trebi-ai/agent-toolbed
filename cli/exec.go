package cli

import (
	"runtime"
	"slices"
	"strings"
)

// mergeEnv gives base with the KEY=VALUE entries of set in place of the
// same keys. Keys on Windows have no case.
func mergeEnv(base, set []string) []string {
	if len(set) == 0 {
		return base
	}
	same := func(a, b string) bool {
		ka, _, _ := strings.Cut(a, "=")
		kb, _, _ := strings.Cut(b, "=")
		return ka == kb || (runtime.GOOS == "windows" && strings.EqualFold(ka, kb))
	}
	out := slices.DeleteFunc(slices.Clone(base), func(e string) bool {
		return slices.ContainsFunc(set, func(s string) bool { return same(e, s) })
	})
	return append(out, set...)
}
