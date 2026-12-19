package agentdoc

import (
	"bytes"
	"errors"
	"flag"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/trebi-ai/agent-toolbed/internal/fakebin"
)

var update = flag.Bool("update", false, "write the golden files again")

func TestMain(m *testing.M) { fakebin.Main(m) }

func TestSkillsIndex(t *testing.T) {
	t.Parallel()
	var b bytes.Buffer
	if err := Print(&b, "toolbed", "0.1.0", nil); err != nil {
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
		{[]string{"toolbed"}, []string{"# Skill: toolbed (SKILL.md)\nSub-files: `toolbed skills toolbed/CONFIG.md`"}, nil},
		{[]string{"toolbed/MISSING.md"}, []string{"# Skill: toolbed (MISSING.md)\n"}, nil},
		{[]string{"toolbed/MISSING.md", "toolbed/VERSIONS.md"}, []string{"# Skill: toolbed (MISSING.md)\n", "\n# Skill: toolbed (VERSIONS.md)\n"}, nil},
		{[]string{"nope"}, nil, ErrUnknownRef},
		{[]string{"toolbed/NOPE.md"}, nil, ErrUnknownRef},
	}
	for _, tt := range tests {
		var b bytes.Buffer
		err := Print(&b, "toolbed", "", tt.refs)
		if !errors.Is(err, tt.err) {
			t.Errorf("%v: err %v; want %v", tt.refs, err, tt.err)
			continue
		}
		if err != nil {
			if !strings.Contains(err.Error(), "toolbed/MISSING.md") {
				t.Errorf("%v: the error does not list the valid refs: %v", tt.refs, err)
			}
			continue
		}
		out := b.String()
		if strings.Contains(out, "\nname: toolbed") || strings.HasPrefix(out, "---") {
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
	if s.Name != "toolbed" || !strings.HasPrefix(s.Description, "Find, add and check") || len(s.Files) != 10 {
		t.Fatalf("skill = %+v", s)
	}
	for _, f := range s.Files {
		if f.Title == "" || f.Size == 0 {
			t.Errorf("%s has no title or no size", f.Name)
		}
	}
}

func TestSetupGolden(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	paths, err := Setup(dir, "toolbed")
	if err != nil {
		t.Fatal(err)
	}
	wantPath := filepath.Join(dir, "toolbed", "SKILL.md")
	if !slices.Equal(paths, []string{wantPath}) {
		t.Fatalf("paths = %q; want [%q]", paths, wantPath)
	}
	got, err := os.ReadFile(wantPath)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join("testdata", "setup", "toolbed", "SKILL.md")
	if *update {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatalf("pointer =\n%s\nwant\n%s", got, want)
	}
}

func TestSetupStable(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	var first []byte
	for i := range 2 {
		if _, err := Setup(dir, "toolbed"); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join(dir, "toolbed", "SKILL.md"))
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = got
		} else if string(got) != string(first) {
			t.Fatalf("second setup differs:\n%s\nwant\n%s", got, first)
		}
	}
	var b bytes.Buffer
	if err := Print(&b, "toolbed", "9.9.9", nil); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(first), "9.9.9") {
		t.Fatalf("the pointer holds a version:\n%s", first)
	}
}

func TestSetupRemovesFullText(t *testing.T) {
	dir := t.TempDir()
	write := func(rel, text string) {
		t.Helper()
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("toolbed/CONFIG.md", "old full text")
	write("toolbed/notes.txt", "keep")
	write("other/x.txt", "sibling")
	if _, err := Setup(dir, "toolbed"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "toolbed", "CONFIG.md")); !os.IsNotExist(err) {
		t.Errorf("CONFIG.md is still there: %v", err)
	}
	for rel, want := range map[string]string{"toolbed/notes.txt": "keep", "other/x.txt": "sibling"} {
		got, err := os.ReadFile(filepath.Join(dir, rel))
		if err != nil || string(got) != want {
			t.Errorf("%s = %q, %v; want %q", rel, got, err, want)
		}
	}
}

func TestSetupRowsRun(t *testing.T) {
	all, err := List()
	if err != nil {
		t.Fatal(err)
	}
	refs, err := Refs()
	if err != nil {
		t.Fatal(err)
	}
	ptr, err := Pointer("toolbed", all[0])
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(ptr), "\n") {
		if !strings.HasPrefix(line, "| ") || strings.HasPrefix(line, "| Task") || strings.HasPrefix(line, "|---") {
			continue
		}
		parts := strings.Split(line, "`")
		if len(parts) < 3 {
			t.Errorf("row has no command: %s", line)
			continue
		}
		fields := strings.Fields(parts[1])
		if len(fields) < 2 || fields[0] != "toolbed" || fields[1] != "skills" {
			t.Errorf("row command = %q", parts[1])
			continue
		}
		ref := strings.Join(fields[2:], " ")
		var b bytes.Buffer
		if ref == "" {
			if err := Print(&b, "toolbed", "", nil); err != nil {
				t.Errorf("row %q: index: %v", parts[1], err)
			}
			continue
		}
		if !slices.Contains(refs, ref) {
			t.Errorf("row %q: %q is not a ref of %v", parts[1], ref, refs)
		}
		if err := Print(&b, "toolbed", "", []string{ref}); err != nil {
			t.Errorf("row %q: %v", parts[1], err)
		}
	}
}

func TestExportMatchesEmbed(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	folder := filepath.Join(dir, "toolbed")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "GONE.md"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	paths, err := Export(dir)
	if err != nil {
		t.Fatal(err)
	}
	all, err := List()
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, s := range all {
		src := s.folder
		if src == "" {
			src = s.Name
		}
		names := []string{skillFile}
		for _, f := range s.Files {
			names = append(names, f.Name)
		}
		for _, name := range names {
			dst := filepath.Join(dir, s.Name, name)
			got, err := os.ReadFile(dst)
			if err != nil {
				t.Fatal(err)
			}
			embed, err := files.ReadFile(path.Join(src, name))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, embed) {
				t.Errorf("%s differs from the embedded file", dst)
			}
			want = append(want, dst)
		}
	}
	if !slices.Equal(paths, want) {
		t.Fatalf("paths = %q; want %q", paths, want)
	}
	if _, err := os.Stat(filepath.Join(folder, "GONE.md")); !os.IsNotExist(err) {
		t.Errorf("GONE.md is still there: %v", err)
	}
}

func TestPointerSharedLines(t *testing.T) {
	all, err := List()
	if err != nil {
		t.Fatal(err)
	}
	ptr, err := Pointer("toolbed", all[0])
	if err != nil {
		t.Fatal(err)
	}
	shared := strings.ReplaceAll(SharedLines, "<cli>", "toolbed")
	shared = strings.ReplaceAll(shared, "<name>", all[0].Name)
	head, bullets, ok := strings.Cut(shared, "- Run ")
	if !ok {
		t.Fatal("SharedLines has no bullets")
	}
	if n := strings.Count(string(ptr), strings.TrimSuffix(head, "\n\n")); n != 1 {
		t.Errorf("the pointer holds the fixed paragraphs %d times", n)
	}
	if n := strings.Count(string(ptr), "- Run "+bullets); n != 1 {
		t.Errorf("the pointer holds the bullets %d times", n)
	}
}

func TestSkillNamesNotVerbs(t *testing.T) {
	all, err := List()
	if err != nil {
		t.Fatal(err)
	}
	flags := []string{"--setup", "--export", "--json"}
	words := append(slices.Clone(Reserved), flags...)
	for _, s := range all {
		names := []string{strings.ToLower(s.Name)}
		for _, f := range s.Files {
			names = append(names, strings.ToLower(strings.TrimSuffix(f.Name, ".md")),
				strings.ToLower(strings.TrimSuffix(s.Name+"/"+f.Name, ".md")))
		}
		for _, name := range names {
			if slices.Contains(words, name) {
				t.Errorf("skill or sub-file name %q equals a reserved word or a flag", name)
			}
		}
	}
}
