package toolbed

import (
	"regexp"
	"strconv"
	"strings"
)

// Version is a parsed version. Raw is the text with no leading v and no
// tool prefix. Parts are up to three numbers; Rest is the text after them.
type Version struct {
	Raw   string
	Parts []int
	Rest  string
}

// versionText finds the numbers of a version after an optional v or tool
// prefix, for example jq-1.7.1.
var versionText = regexp.MustCompile(`^(?:v|[A-Za-z][\w.+-]*?-)?(\d+(?:\.\d+){0,2})(.*)$`)

// ParseVersion reads a version. A text with no number gives no parts.
func ParseVersion(s string) Version {
	s = strings.TrimSpace(s)
	g := versionText.FindStringSubmatch(s)
	if g == nil {
		return Version{Raw: s}
	}
	v := Version{Raw: g[1] + g[2], Rest: g[2]}
	for _, p := range strings.Split(g[1], ".") {
		n, err := strconv.Atoi(p)
		if err != nil {
			return Version{Raw: s}
		}
		v.Parts = append(v.Parts, n)
	}
	return v
}

// Accepts is true when local is close enough to locked: exact needs the
// same text, minor the same first two numbers, major the same first number.
// A missing number counts as 0. A version with no numbers needs the same
// text. An empty Match is minor.
func (m Match) Accepts(locked, local Version) bool {
	if len(locked.Parts) == 0 || len(local.Parts) == 0 || m == MatchExact {
		return locked.Raw == local.Raw
	}
	n := 2
	if m == MatchMajor {
		n = 1
	}
	for i := range n {
		if locked.part(i) != local.part(i) {
			return false
		}
	}
	return true
}

// part gives the number at i, or 0 when the version has no such number.
func (v Version) part(i int) int {
	if i < len(v.Parts) {
		return v.Parts[i]
	}
	return 0
}
