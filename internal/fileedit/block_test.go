package fileedit

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

var plain = Block{}

func TestBlockApply(t *testing.T) {
	t.Parallel()
	blockText := plain.Begin() + beginNote + "\nLINE\n" + plain.End() + "\n"
	tests := []struct {
		name, in, want, orig string
	}{
		{"empty", "", blockText, ""},
		{"no newline at the end", "a=1", "a=1\n" + strings.TrimSuffix(blockText, "\n"), "a=1"},
		{"lines", "a=1\nb=2\n", "a=1\nb=2\n" + blockText, "a=1\nb=2\n"},
		{"block in the middle", "a=1\n" + plain.Begin() + "\nOLD\n" + plain.End() + "\nb=2\n", "a=1\nb=2\n" + blockText, "a=1\nb=2\n"},
		{"two blocks", plain.Begin() + "\nX\n" + plain.End() + "\na=1\n" + plain.Begin() + "\nY\n" + plain.End() + "\n", "a=1\n" + blockText, "a=1\n"},
		{"crlf", "a=1\r\nb=2\r\n", "a=1\r\nb=2\r\n" + strings.ReplaceAll(blockText, "\n", "\r\n"), "a=1\r\nb=2\r\n"},
	}
	for _, tt := range tests {
		got, changed := plain.Apply([]byte(tt.in), "LINE\n")
		if string(got) != tt.want || changed != (tt.in != tt.want) {
			t.Errorf("%s: Apply =\n%q %v\nwant\n%q", tt.name, got, changed, tt.want)
			continue
		}
		if again, changed := plain.Apply(got, "LINE"); changed || string(again) != tt.want {
			t.Errorf("%s: a second Apply changes the file: %q", tt.name, again)
		}
		if n, broken := plain.Count(got); n != 1 || broken {
			t.Errorf("%s: Count = %d %v", tt.name, n, broken)
		}
		if body, _ := plain.Body(got); body != "LINE\n" {
			t.Errorf("%s: Body = %q", tt.name, body)
		}
		if back, _ := plain.Remove(got); string(back) != tt.orig {
			t.Errorf("%s: Remove = %q; want %q", tt.name, back, tt.orig)
		}
	}
}

func TestBlockRemove(t *testing.T) {
	t.Parallel()
	in := "# >>> conda >>>\nc\n# <<< conda <<<\na=1\n" + plain.Begin() + "\nX\n" + plain.End() + "\nb=2 # " + plain.End() + "\n"
	got, changed := plain.Remove([]byte(in))
	if !changed || string(got) != "# >>> conda >>>\nc\n# <<< conda <<<\na=1\nb=2 # "+plain.End()+"\n" {
		t.Fatalf("Remove = %q", got)
	}
	broken := "a=1\n" + plain.Begin() + "\nX\nb=2\n"
	if got, changed := plain.Remove([]byte(broken)); changed || string(got) != broken {
		t.Fatalf("Remove of a broken block = %q %v", got, changed)
	}
	if n, b := plain.Count([]byte(broken)); n != 0 || !b {
		t.Fatalf("Count = %d %v; want broken", n, b)
	}
	if got, changed := plain.Apply([]byte(broken), "Y"); changed || string(got) != broken {
		t.Fatalf("Apply of a broken file = %q", got)
	}
	nested := plain.Begin() + "\n" + plain.Begin() + "\nX\n" + plain.End() + "\n"
	if n, b := plain.Count([]byte(nested)); n != 1 || !b {
		t.Fatalf("nested: Count = %d %v", n, b)
	}
}

func TestNamedBlocks(t *testing.T) {
	t.Parallel()
	mcp := Block{Name: "mcp"}
	plainText := plain.Begin() + beginNote + "\nPATH=1\n" + plain.End() + "\n"
	mcpText := mcp.Begin() + beginNote + "\nMCP=1\n" + mcp.End() + "\n"
	both := []byte("a=1\n" + plainText + mcpText)

	if n, broken := plain.Count(both); n != 1 || broken {
		t.Fatalf("plain Count = %d %v", n, broken)
	}
	if n, broken := mcp.Count(both); n != 1 || broken {
		t.Fatalf("mcp Count = %d %v", n, broken)
	}

	got, changed := mcp.Apply(both, "MCP=2")
	if !changed || !strings.Contains(string(got), plainText) {
		t.Fatalf("mcp Apply changed the plain block:\n%s", got)
	}
	if body, _ := mcp.Body(got); body != "MCP=2\n" {
		t.Fatalf("mcp Body = %q", body)
	}
	if body, _ := plain.Body(got); body != "PATH=1\n" {
		t.Fatalf("plain Body = %q", body)
	}

	got, changed = plain.Apply(got, "PATH=2")
	if !changed || !strings.Contains(string(got), mcp.Begin()+beginNote+"\nMCP=2\n"+mcp.End()+"\n") {
		t.Fatalf("plain Apply changed the mcp block:\n%s", got)
	}

	got, changed = plain.Remove(got)
	if !changed || !strings.Contains(string(got), mcp.Begin()+beginNote+"\nMCP=2\n"+mcp.End()+"\n") {
		t.Fatalf("plain Remove changed the mcp block:\n%s", got)
	}
	if n, broken := plain.Count(got); n != 0 || broken {
		t.Fatalf("plain Count after Remove = %d %v", n, broken)
	}

	// The plain marker does not see a named block.
	if n, broken := plain.Count([]byte(mcpText)); n != 0 || broken {
		t.Fatalf("plain sees mcp: Count = %d %v", n, broken)
	}
	if _, ok := plain.Body([]byte(mcpText)); ok {
		t.Fatal("plain Body finds mcp")
	}
}

func TestEditorBackup(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	backups := filepath.Join(home, ".toolbed", "backups")
	at := time.Date(2026, 12, 7, 10, 14, 5, 0, time.UTC)
	ed := NewEditor(backups, home, func() time.Time { return at })
	rc := filepath.Join(home, ".bashrc")
	if err := os.WriteFile(rc, []byte("a=1\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	apply := func(c []byte) ([]byte, bool, error) { out, ch := plain.Apply(c, "LINE"); return out, ch, nil }
	res, err := ed.Edit(rc, apply)
	want := filepath.Join(backups, "2026-12-07T10-14-05", ".bashrc")
	if err != nil || !res.Changed || res.Backup != want {
		t.Fatalf("Edit = %+v, %v; want backup %s", res, err, want)
	}
	if b, _ := os.ReadFile(want); string(b) != "a=1\n" {
		t.Fatalf("backup = %q", b)
	}
	// Windows has no unix modes.
	if st, _ := os.Stat(want); runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Fatalf("backup mode %v", st.Mode())
	}
	if st, _ := os.Stat(rc); runtime.GOOS != "windows" && st.Mode().Perm() != 0o640 {
		t.Fatalf("the file lost its mode: %v", st.Mode())
	}
	res, err = ed.Edit(rc, apply)
	if err != nil || res.Changed || res.Backup != "" {
		t.Fatalf("no change: %+v, %v", res, err)
	}
	if des, _ := os.ReadDir(filepath.Dir(want)); len(des) != 1 {
		t.Fatalf("%d backups; want 1", len(des))
	}

	// A symlinked file: the real file changes, and the link stays.
	real := filepath.Join(home, "dotfiles", "zshrc")
	if err := os.MkdirAll(filepath.Dir(real), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(real, []byte("z=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, ".zshrc")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if _, err := ed.Edit(link, apply); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Lstat(link); fi.Mode()&os.ModeSymlink == 0 {
		t.Fatal("the link became a file")
	}
	if b, _ := os.ReadFile(real); !strings.Contains(string(b), "LINE") {
		t.Fatalf("real file = %q", b)
	}

	// A dry run writes nothing.
	res, err = ed.DryRun().Edit(rc, func([]byte) ([]byte, bool, error) { return []byte("x"), true, nil })
	if b, _ := os.ReadFile(rc); err != nil || !res.Changed || string(b) == "x" {
		t.Fatalf("dry run: %+v %v %q", res, err, b)
	}
}

func TestPwshBlockKeepsCRLF(t *testing.T) {
	t.Parallel()
	in := "\ufeffSet-Alias ll Get-ChildItem\r\n$x = 1\r\n"
	out, changed := plain.Apply([]byte(in), "if (Test-Path 'x') { ok }")
	if !changed || !strings.HasPrefix(string(out), in) || strings.Count(string(out), "\n") != strings.Count(string(out), "\r\n") {
		t.Fatalf("Apply = %q", out)
	}
	back, _ := plain.Remove(out)
	if string(back) != in {
		t.Fatalf("Remove = %q, want %q", back, in)
	}
}
