package toolbed

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestTrustAllows(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "trust.json")
	tr, err := LoadTrust(path)
	if err != nil {
		t.Fatal(err)
	}
	root := "/repo/one"
	src := SkillSource("github:owner/repo/skills/a")
	if tr.Allows(root, "a", src) {
		t.Fatal("an empty trust allows a skill")
	}
	tr.Set(TrustedRepo{Root: root, Skills: map[string]SkillSource{"a": src}, At: testTime()})
	if !tr.Allows(root, "a", src) {
		t.Fatal("the trusted skill is not allowed")
	}
	if tr.Allows(root, "new-skill", src) {
		t.Fatal("a new skill name is allowed")
	}
	if tr.Allows(root, "a", "github:owner/repo/skills/b") {
		t.Fatal("a changed source is allowed")
	}
	if tr.Allows("/repo/two", "a", src) {
		t.Fatal("another repository is allowed")
	}
	if err := tr.Save(); err != nil {
		t.Fatal(err)
	}
	again, err := LoadTrust(path)
	if err != nil {
		t.Fatal(err)
	}
	if !again.Allows(root, "a", src) || again.Allows(root, "new-skill", src) {
		t.Fatal("the saved trust does not survive")
	}
	cmd := SkillSpec{Command: []string{"cli", "skills", "--setup", "{dir}"}}
	if got, want := trustSource(cmd), SkillSource("command:cli skills --setup {dir}"); got != want {
		t.Fatalf("trustSource(command) = %q, want %q", got, want)
	}
}

func TestTrustRepoRevoke(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	r := m.repo()
	m.write(filepath.Join(r, RepoFileName), `tools:
  notes:
    skills: {from: "local:./skills/notes"}
`)
	m.write(filepath.Join(r, "skills", "notes", "SKILL.md"), "# Notes\n")
	b := m.open(Options{WorkDir: r})
	res, err := b.TrustRepo(t.Context(), r, TrustOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Root != r || len(res.Skills) != 1 {
		t.Fatalf("result = %+v", res)
	}
	got := res.Skills[0]
	if got.Tool != "notes" || got.Skill != "notes" || got.Source != "local:./skills/notes" || !got.Trusted {
		t.Fatalf("skill = %+v", got)
	}
	if res.Tools == nil {
		t.Fatal("Tools is null; it is an empty list")
	}
	tr, err := LoadTrust(b.Home().Trust())
	if err != nil {
		t.Fatal(err)
	}
	if !tr.Allows(r, "notes", "local:./skills/notes") {
		t.Fatal("TrustRepo did not record the skill")
	}
	res, err = b.TrustRepo(t.Context(), r, TrustOptions{Revoke: true})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Revoked || len(res.Skills) != 1 || res.Skills[0].Trusted {
		t.Fatalf("revoke result = %+v", res)
	}
	tr, err = LoadTrust(b.Home().Trust())
	if err != nil {
		t.Fatal(err)
	}
	if tr.Allows(r, "notes", "local:./skills/notes") {
		t.Fatal("revoke left the skill trusted")
	}
	if _, err := m.open(Options{ReadOnly: true}).TrustRepo(t.Context(), r, TrustOptions{}); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("read-only err = %v, want ErrReadOnly", err)
	}
	if _, err := b.TrustRepo(t.Context(), t.TempDir(), TrustOptions{}); !errors.Is(err, ErrNoRepository) {
		t.Fatalf("no repository err = %v, want ErrNoRepository", err)
	}
}

func TestTrustRepoRecordsSources(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	r := m.repo()
	file := m.write(filepath.Join(r, RepoFileName), "needs: [jq]\ntools:\n  jq:\n    from: \"github:jqlang/jq@1.7.1\"\n")
	b := m.open(Options{WorkDir: r})
	res, err := b.TrustRepo(t.Context(), r, TrustOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want := TrustTool{Tool: "jq", Source: "github:jqlang/jq@1.7.1", Trusted: true}
	if len(res.Tools) != 1 || res.Tools[0] != want {
		t.Fatalf("tools = %+v, want %+v", res.Tools, want)
	}
	tr, err := LoadTrust(b.Home().Trust())
	if err != nil {
		t.Fatal(err)
	}
	if !tr.AllowsTool(r, "jq", "github:jqlang/jq@1.7.1") || tr.AllowsTool(r, "jq", "github:jqlang/jq@1.8.0") {
		t.Fatal("the record does not hold the tool source")
	}
	if d, ok := b.Set().Lookup("jq"); !ok || d.Spec.From != "github:jqlang/jq@1.7.1" {
		t.Fatalf("after the trust: jq = %+v, want the source", d)
	}
	res, err = b.TrustRepo(t.Context(), r, TrustOptions{Revoke: true})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Revoked || len(res.Tools) != 1 || res.Tools[0].Trusted {
		t.Fatalf("revoke result = %+v", res)
	}
	if tr, err = LoadTrust(b.Home().Trust()); err != nil {
		t.Fatal(err)
	}
	if tr.AllowsTool(r, "jq", "github:jqlang/jq@1.7.1") {
		t.Fatal("revoke left the tool source trusted")
	}
	if d, ok := m.open(Options{WorkDir: r}).Set().Lookup("jq"); !ok || d.Spec.From != "" {
		t.Fatalf("after the revoke: jq = %+v, want no from", d)
	}
	if _, err := b.TrustRepo(t.Context(), r, TrustOptions{}); err != nil {
		t.Fatal(err)
	}
	m.write(file, "needs: [jq]\ntools:\n  jq:\n    from: \"github:jqlang/jq@1.8.0\"\n")
	res, err = b.TrustRepo(t.Context(), r, TrustOptions{DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Tools) != 1 || res.Tools[0].Trusted {
		t.Fatalf("a changed source is trusted: %+v", res.Tools)
	}
}

func TestTrustFileMode(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	r := m.repo()
	m.write(filepath.Join(r, RepoFileName), `tools:
  notes:
    skills: {from: "local:./skills/notes"}
`)
	m.write(filepath.Join(r, "skills", "notes", "SKILL.md"), "# Notes\n")
	b := m.open(Options{WorkDir: r})
	if _, err := b.TrustRepo(t.Context(), r, TrustOptions{}); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(b.Home().Trust())
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Fatalf("trust.json mode = %o, want 600", st.Mode().Perm())
	}
}

func testTime() time.Time { return time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC) }
