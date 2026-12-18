package toolbed

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/trebi-ai/agent-toolbed/harness"
)

func TestParseSkillSource(t *testing.T) {
	t.Parallel()
	good := []struct {
		in   string
		kind SkillKind
	}{
		{"own", SkillOwn},
		{"github:o/r", SkillGitHub},
		{"github:owner/repo/path", SkillGitHub},
		{"github:owner/repo/path@main", SkillGitHub},
		{"github:owner/repo@v1.2.3", SkillGitHub},
		{"local:~/notes/skills/x", SkillLocal},
		{"local:/opt/skills/x", SkillLocal},
		{"local:./skills/x", SkillLocal},
	}
	for _, tt := range good {
		src, err := ParseSkillSource(tt.in)
		if err != nil {
			t.Errorf("ParseSkillSource(%q): %v", tt.in, err)
			continue
		}
		if got := src.Kind(); got != tt.kind {
			t.Errorf("ParseSkillSource(%q).Kind() = %q, want %q", tt.in, got, tt.kind)
		}
	}
	for _, in := range []string{"github:o", "github:o/r/../x", "local:rel/path", "ftp:x", "github:", "local:~/../x"} {
		if _, err := ParseSkillSource(in); !errors.Is(err, ErrInvalid) {
			t.Errorf("ParseSkillSource(%q): err = %v, want ErrInvalid", in, err)
		}
	}
	src, _ := ParseSkillSource("github:owner/repo/a/b@ref")
	if o, r, p, ref, ok := src.GitHub(); !ok || o != "owner" || r != "repo" || p != "a/b" || ref != "ref" {
		t.Errorf("GitHub = %q %q %q %q %v", o, r, p, ref, ok)
	}
	if _, _, _, _, ok := (SkillSource("own")).GitHub(); ok {
		t.Error("own is github")
	}
	src, _ = ParseSkillSource("local:~/skills/x")
	if p, ok := src.Local("/home/u", "/base"); !ok || p != filepath.Join("/home/u", "skills", "x") {
		t.Errorf("Local ~ = %q, %v", p, ok)
	}
	src, _ = ParseSkillSource("local:./skills/x")
	if p, ok := src.Local("/home/u", "/base"); !ok || p != filepath.Join("/base", "skills", "x") {
		t.Errorf("Local ./ = %q, %v", p, ok)
	}
}

func TestSkillSpecYAML(t *testing.T) {
	t.Parallel()
	good := []struct {
		name string
		text string
		want SkillSpec
	}{
		{"own", "own\n", SkillSpec{From: SkillSource("own")}},
		{"mapping own", "from: own\n", SkillSpec{From: SkillSource("own")}},
		{"command", "command: [slack-cli, skills, --setup, \"{dir}\"]\n",
			SkillSpec{Command: []string{"slack-cli", "skills", "--setup", "{dir}"}}},
		{"git", "from: github:blader/humanizer/skills/humanizer@main\n",
			SkillSpec{From: "github:blader/humanizer/skills/humanizer@main"}},
		{"for", "from: own\nfor: {codex: report@codex}\n",
			SkillSpec{From: SkillSource("own"), For: map[harness.ID]string{"codex": "report@codex"}}},
		{"harnesses", "from: local:~/notes/skills/x\nharnesses: [grok]\n",
			SkillSpec{From: "local:~/notes/skills/x", Harnesses: []harness.ID{"grok"}}},
	}
	for _, tt := range good {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var s SkillSpec
			if err := yaml.Unmarshal([]byte(tt.text), &s); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if !reflect.DeepEqual(s, tt.want) {
				t.Fatalf("spec = %+v, want %+v", s, tt.want)
			}
		})
	}
	bad := map[string]string{
		"both command and from": "command: [cli, skills, --setup, \"{dir}\"]\nfrom: own\n",
		"command without dir":   "command: [cli, skills, --setup]\n",
		"command with two dir":  "command: [cli, \"{dir}\", \"{dir}\"]\n",
		"unknown key":           "from: own\nfoo: bar\n",
		"unknown harness":       "from: own\nharnesses: [nope]\n",
		"unknown for harness":   "from: own\nfor: {nope: x@y}\n",
		"bad variant":           "from: own\nfor: {codex: x}\n",
		"bad source":            "from: ftp:x\n",
		"bad scalar":            "copy\n",
	}
	for name, text := range bad {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var s SkillSpec
			err := yaml.Unmarshal([]byte(text), &s)
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("err = %v, want ErrInvalid", err)
			}
			if !strings.Contains(err.Error(), "line ") {
				t.Fatalf("err = %v, want a line", err)
			}
		})
	}
}

func TestSkillSpecNode(t *testing.T) {
	t.Parallel()
	specs := []string{
		"own\n",
		"command: [cli, skills, --setup, \"{dir}\"]\n",
		"from: github:o/r/p\n",
		"from: own\nfor: {codex: report@codex}\nharnesses: [grok]\n",
	}
	for _, text := range specs {
		var s SkillSpec
		if err := yaml.Unmarshal([]byte(text), &s); err != nil {
			t.Fatal(err)
		}
		first, err := yaml.Marshal(s.node())
		if err != nil {
			t.Fatal(err)
		}
		var again SkillSpec
		if err := yaml.Unmarshal(first, &again); err != nil {
			t.Fatalf("unmarshal %q: %v", first, err)
		}
		second, err := yaml.Marshal(again.node())
		if err != nil {
			t.Fatal(err)
		}
		if string(first) != string(second) || !reflect.DeepEqual(s, again) {
			t.Errorf("%q round trip:\n%s\nvs\n%s", text, first, second)
		}
	}
}

func TestSkillHash(t *testing.T) {
	t.Parallel()
	mk := func(files map[string]string, order []string, mode os.FileMode) string {
		dir := t.TempDir()
		for _, p := range order {
			if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, p)), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, p), []byte(files[p]), mode); err != nil {
				t.Fatal(err)
			}
		}
		return dir
	}
	a := mk(map[string]string{"SKILL.md": "one", "sub/x.txt": "two"}, []string{"SKILL.md", "sub/x.txt"}, 0o600)
	b := mk(map[string]string{"SKILL.md": "one", "sub/x.txt": "two"}, []string{"sub/x.txt", "SKILL.md"}, 0o600)
	ha, err := SkillHash(os.DirFS(a))
	if err != nil {
		t.Fatal(err)
	}
	hb, err := SkillHash(os.DirFS(b))
	if err != nil {
		t.Fatal(err)
	}
	if ha != hb || !strings.HasPrefix(ha, "sha256:") || len(ha) != len("sha256:")+64 {
		t.Fatalf("hashes %q %q", ha, hb)
	}
	if err := os.WriteFile(filepath.Join(a, "new.txt"), []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	if h, _ := SkillHash(os.DirFS(a)); h == ha {
		t.Error("a new file gave the same hash")
	}
	if err := os.MkdirAll(filepath.Join(a, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(a, ".git", "HEAD"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(a, ".DS_Store"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	before, _ := SkillHash(os.DirFS(a))
	if err := os.WriteFile(filepath.Join(a, ".git", "other"), []byte("y"), 0o600); err != nil {
		t.Fatal(err)
	}
	if after, _ := SkillHash(os.DirFS(a)); after != before {
		t.Error(".git changed the hash")
	}
	if runtime.GOOS != "windows" {
		execDir := t.TempDir()
		p := filepath.Join(execDir, "run.sh")
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		h0, _ := SkillHash(os.DirFS(execDir))
		if err := os.Chmod(p, 0o700); err != nil {
			t.Fatal(err)
		}
		if h1, _ := SkillHash(os.DirFS(execDir)); h1 == h0 {
			t.Error("an exec bit gave the same hash")
		}
		linkDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(linkDir, "f"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("f", filepath.Join(linkDir, "l")); err != nil {
			t.Skipf("symlink: %v", err)
		}
		l0, _ := SkillHash(os.DirFS(linkDir))
		if err := os.Remove(filepath.Join(linkDir, "l")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("g", filepath.Join(linkDir, "l")); err != nil {
			t.Fatal(err)
		}
		if l1, _ := SkillHash(os.DirFS(linkDir)); l1 == l0 {
			t.Error("another link target gave the same hash")
		}
	}
}

func TestLockSkillYAML(t *testing.T) {
	t.Parallel()
	sha := "sha256:" + strings.Repeat("ab", 32)
	for _, in := range []LockSkill{
		{SHA256: sha},
		{SHA256: sha, Commit: strings.Repeat("cd", 20)},
	} {
		data, err := yaml.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		var out LockSkill
		if err := yaml.Unmarshal(data, &out); err != nil {
			t.Fatalf("%s: %v", data, err)
		}
		if out != in {
			t.Errorf("round trip %s = %+v, want %+v", data, out, in)
		}
	}
}
