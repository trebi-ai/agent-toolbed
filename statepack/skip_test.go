package statepack

import (
	"testing"
)

func TestSkipListMatch(t *testing.T) {
	t.Parallel()
	tests := []struct {
		pattern string
		rel     string
		want    bool
	}{
		{"bin", "bin", true},
		{"bin", "bin/x", true},
		{"bin", "a/bin", false},
		{"bin", "binary", false},
		{"bin/", "bin/x", true},
		{"cache/http", "cache/http/a", true},
		{"cache/http", "cache/http", true},
		{"cache/http", "cache", false},
		{"**/node_modules", "a/b/node_modules/x", true},
		{"**/node_modules", "node_modules", true},
		{"**/node_modules", "a/node_modules2", false},
		{"logs/*.gz", "logs/a.gz", true},
		{"logs/*.gz", "logs/a.txt", false},
		{"*.log", "x.log", true},
		{"*.log", "a/x.log", false},
		{"[", "[", false},
		{"", "x", false},
		{"../x", "x", false},
		{"/bin", "bin", false},
	}
	for _, tt := range tests {
		if got := (SkipList{tt.pattern}).Match(tt.rel); got != tt.want {
			t.Errorf("%q matches %q = %v, want %v", tt.pattern, tt.rel, got, tt.want)
		}
	}
	if bad := (SkipList{"bin", "[", "**/x"}).Invalid(); len(bad) != 1 || bad[0] != "[" {
		t.Fatalf("invalid = %q", bad)
	}
}

func TestPlanBadSkip(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	writeTree(t, home+"/.tool", map[string]string{"a": "x"})
	plan, err := newTestPacker(t, home, nil, "linux").Plan(t.Context(), []Entry{{Tool: "tool", Path: "~/.tool", Skip: []string{"["}}})
	if err != nil {
		t.Fatal(err)
	}
	w := plan.Items[0].Warnings
	if len(w) != 1 || w[0].Code != WarnBadSkip || w[0].Path != "[" {
		t.Fatalf("warnings = %+v", w)
	}
}
