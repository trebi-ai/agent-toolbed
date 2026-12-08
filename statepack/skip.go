package statepack

import (
	"path"
	"strings"
)

// SkipList is the skip patterns of one state folder.
type SkipList []string

// Match tells if the skip list keeps rel out of the pack. rel is a slash
// path relative to the state folder. A pattern with no slash matches a
// top-level child; a pattern with a slash matches from the top; **/<p>
// matches <p> at any depth. A match on a folder also matches all below it.
// An invalid pattern matches nothing.
func (s SkipList) Match(rel string) bool {
	parts := strings.Split(rel, "/")
	for _, p := range s {
		if !validSkip(p) {
			continue
		}
		p = strings.TrimSuffix(p, "/")
		rest, deep := strings.CutPrefix(p, "**/")
		pat := strings.Split(rest, "/")
		if !deep {
			if matchParts(pat, parts) {
				return true
			}
			continue
		}
		for i := range parts {
			if matchParts(pat, parts[i:]) {
				return true
			}
		}
	}
	return false
}

// Invalid gives the patterns that match nothing because they are not valid.
func (s SkipList) Invalid() []string {
	var out []string
	for _, p := range s {
		if !validSkip(p) {
			out = append(out, p)
		}
	}
	return out
}

// validSkip is false for an empty pattern, an absolute pattern, a pattern
// with .., and a pattern that path.Match does not accept.
func validSkip(p string) bool {
	p = strings.TrimSuffix(p, "/")
	p = strings.TrimPrefix(p, "**/")
	if p == "" || strings.HasPrefix(p, "/") {
		return false
	}
	for _, part := range strings.Split(p, "/") {
		if part == "" || part == ".." || part == "." {
			return false
		}
		if _, err := path.Match(part, ""); err != nil {
			return false
		}
	}
	return true
}

// matchParts is true when pat matches the first len(pat) parts.
func matchParts(pat, parts []string) bool {
	if len(parts) < len(pat) {
		return false
	}
	for i, p := range pat {
		if ok, _ := path.Match(p, parts[i]); !ok { // validSkip checked the pattern
			return false
		}
	}
	return true
}
