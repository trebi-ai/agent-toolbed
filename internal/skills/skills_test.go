package skills

import (
	"bytes"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trebi-ai/agent-toolbed/internal/fakebin"
)

var update = flag.Bool("update", false, "write the golden files again")

func TestMain(m *testing.M) { fakebin.Main(m) }

func TestSkillsIndex(t *testing.T) {
	t.Parallel()
	var b bytes.Buffer
	if err := Print(&b, "agent-toolbed", "0.1.0", nil); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join("testdata", "index.golden")
	if *update {
		if err := os.WriteFile(p, b.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if b.String() != string(want) {
		t.Fatalf("index =\n%s\nwant\n%s", b.String(), want)
	}
}

func TestSkillsRefs(t *testing.T) {
	t.Parallel()
	tests := []struct {
		refs   []string
		starts []string
		err    error
	}{
		{[]string{"agent-toolbed"}, []string{"# Skill: agent-toolbed (SKILL.md)\nSub-files: `agent-toolbed skills agent-toolbed/CONFIG.md`"}, nil},
		{[]string{"agent-toolbed/MISSING.md"}, []string{"# Skill: agent-toolbed (MISSING.md)\n"}, nil},
		{[]string{"agent-toolbed/MISSING.md", "agent-toolbed/VERSIONS.md"}, []string{"# Skill: agent-toolbed (MISSING.md)\n", "\n# Skill: agent-toolbed (VERSIONS.md)\n"}, nil},
		{[]string{"nope"}, nil, ErrUnknownRef},
		{[]string{"agent-toolbed/NOPE.md"}, nil, ErrUnknownRef},
	}
	for _, tt := range tests {
		var b bytes.Buffer
		err := Print(&b, "agent-toolbed", "", tt.refs)
		if !errors.Is(err, tt.err) {
			t.Errorf("%v: err %v; want %v", tt.refs, err, tt.err)
			continue
		}
		if err != nil {
			if !strings.Contains(err.Error(), "agent-toolbed/MISSING.md") {
				t.Errorf("%v: the error does not list the valid refs: %v", tt.refs, err)
			}
			continue
		}
		out := b.String()
		if strings.Contains(out, "\nname: agent-toolbed") || strings.HasPrefix(out, "---") {
			t.Errorf("%v: the front matter is in the output", tt.refs)
		}
		for _, s := range tt.starts {
			if !strings.Contains(out, s) {
				t.Errorf("%v: no %q in\n%s", tt.refs, s, out)
			}
		}
		if !strings.HasPrefix(out, tt.starts[0]) {
			t.Errorf("%v: output starts with %q", tt.refs, out[:min(60, len(out))])
		}
	}
}

func TestList(t *testing.T) {
	t.Parallel()
	all, err := List()
	if err != nil || len(all) != 1 {
		t.Fatalf("List = %v, %v", all, err)
	}
	s := all[0]
	if s.Name != "agent-toolbed" || !strings.HasPrefix(s.Description, "Find, add and check") || len(s.Files) != 6 {
		t.Fatalf("skill = %+v", s)
	}
	for _, f := range s.Files {
		if f.Title == "" || f.Size == 0 {
			t.Errorf("%s has no title or no size", f.Name)
		}
	}
}
