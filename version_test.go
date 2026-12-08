package toolbed

import (
	"slices"
	"testing"
)

func TestParseVersion(t *testing.T) {
	t.Parallel()
	tests := []struct {
		in    string
		raw   string
		parts []int
		rest  string
	}{
		{"1.6", "1.6", []int{1, 6}, ""},
		{"v1.6.8", "1.6.8", []int{1, 6, 8}, ""},
		{"7.1.1-41", "7.1.1-41", []int{7, 1, 1}, "-41"},
		{"2024.10.1", "2024.10.1", []int{2024, 10, 1}, ""},
		{"jq-1.7.1", "1.7.1", []int{1, 7, 1}, ""},
		{"abc", "abc", nil, ""},
	}
	for _, tt := range tests {
		v := ParseVersion(tt.in)
		if v.Raw != tt.raw || !slices.Equal(v.Parts, tt.parts) || v.Rest != tt.rest {
			t.Errorf("ParseVersion(%q) = %+v", tt.in, v)
		}
	}
}

func TestMatchAccepts(t *testing.T) {
	t.Parallel()
	tests := []struct {
		m             Match
		locked, local string
		want          bool
	}{
		{MatchExact, "1.2.0", "1.2.0", true},
		{MatchExact, "1.2.0", "v1.2.0", true},
		{MatchExact, "1.2.0", "1.2.5", false},
		{MatchExact, "1.2", "1.2.0", false},
		{MatchMinor, "1.2.0", "1.2.5", true},
		{MatchMinor, "1.2.0", "1.2", true},
		{MatchMinor, "1.2.0", "1.3.0", false},
		{MatchMinor, "1.2.0", "3.0.0", false},
		{MatchMajor, "1.2.0", "1.3.0", true},
		{MatchMajor, "1.2.0", "3.0.0", false},
		{"", "1.2.0", "1.2.5", true},
		{MatchMinor, "abc", "abc", true},
		{MatchMinor, "abc", "abd", false},
		{MatchMajor, "abc", "1.2.0", false},
	}
	for _, tt := range tests {
		if got := tt.m.Accepts(ParseVersion(tt.locked), ParseVersion(tt.local)); got != tt.want {
			t.Errorf("%q.Accepts(%s, %s) = %v", tt.m, tt.locked, tt.local, got)
		}
	}
}
