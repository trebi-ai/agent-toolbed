package toolbed

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trebi-ai/agent-toolbed/harness"
)

func TestScanGroups(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	buildSkillFolders(t, root)
	scan, err := scanBed(t, root, productLayer(t, root)).ScanSkills(t.Context(), ScanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]SkillGroupKind{
		"shared": GroupSame, "stash": GroupSame, "stubbed": GroupSame, "linked": GroupSame,
		"conflict": GroupConflict, "solo": GroupOneHarness, "looked": GroupOneHarness,
		"made": GroupProduct, "empty": GroupNotSkill, "gone": GroupBroken,
		"synced": GroupVendor, ".trash": GroupVendor, ".system": GroupVendor, "skills-cursor": GroupVendor,
		"held": GroupManaged,
	}
	if len(scan.Groups) != len(want) {
		t.Fatalf("groups = %d, want %d: %+v", len(scan.Groups), len(want), scan.Groups)
	}
	for name, kind := range want {
		if g := findSkillGroup(t, scan, name); g.Kind != kind {
			t.Errorf("group %s kind = %s, want %s", name, g.Kind, kind)
		}
	}
	wantCounts := map[SkillGroupKind]int{GroupSame: 4, GroupConflict: 1, GroupOneHarness: 2,
		GroupProduct: 1, GroupNotSkill: 1, GroupBroken: 1, GroupVendor: 4, GroupManaged: 1}
	if len(scan.Counts) != len(wantCounts) {
		t.Fatalf("counts = %+v, want %+v", scan.Counts, wantCounts)
	}
	for k, n := range wantCounts {
		if scan.Counts[k] != n {
			t.Errorf("counts[%s] = %d, want %d", k, scan.Counts[k], n)
		}
	}
	if len(scan.Folders) == 0 {
		t.Fatal("no scan folders")
	}
}

func TestScanStubResolves(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	buildSkillFolders(t, root)
	scan, err := scanBed(t, root, productLayer(t, root)).ScanSkills(t.Context(), ScanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	g := findSkillGroup(t, scan, "stubbed")
	if g.Kind != GroupSame || len(g.Entries) != 2 || len(g.Hashes) != 1 {
		t.Fatalf("stubbed = %+v", g)
	}
	kinds := map[SkillEntryKind]int{}
	for _, e := range g.Entries {
		kinds[e.Kind]++
		if e.Kind == EntryStub && e.Real != resolveClean(filepath.Join(root, ".agents", "skills", "stubbed")) {
			t.Errorf("stub real = %q", e.Real)
		}
	}
	if kinds[EntryStub] != 1 || kinds[EntryFolder] != 1 {
		t.Fatalf("stub kinds = %+v", kinds)
	}
}

func TestScanLinkBetweenHarnesses(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	buildSkillFolders(t, root)
	scan, err := scanBed(t, root, productLayer(t, root)).ScanSkills(t.Context(), ScanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	g := findSkillGroup(t, scan, "linked")
	if g.Kind != GroupSame {
		t.Fatalf("linked kind = %s", g.Kind)
	}
	found := false
	for _, e := range g.Entries {
		if e.Kind == EntryLink {
			found = true
			if e.Target != "../../.agents/skills/linked" {
				t.Errorf("link target = %q", e.Target)
			}
			if e.Real != resolveClean(filepath.Join(root, ".agents", "skills", "linked")) {
				t.Errorf("link real = %q", e.Real)
			}
		}
	}
	if !found {
		t.Fatalf("no link entry: %+v", g.Entries)
	}
}

func TestScanConflict(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	buildSkillFolders(t, root)
	scan, err := scanBed(t, root, productLayer(t, root)).ScanSkills(t.Context(), ScanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	g := findSkillGroup(t, scan, "conflict")
	if g.Kind != GroupConflict || len(g.Hashes) != 3 {
		t.Fatalf("conflict = %+v", g)
	}
}

func TestScanOneHarness(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	buildSkillFolders(t, root)
	scan, err := scanBed(t, root, productLayer(t, root)).ScanSkills(t.Context(), ScanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"solo", "looked"} {
		g := findSkillGroup(t, scan, name)
		if g.Kind != GroupOneHarness || !slices.Equal(g.Harnesses, []harness.ID{harness.Grok}) {
			t.Errorf("%s = %+v", name, g)
		}
	}
	g := findSkillGroup(t, scan, "looked")
	if len(g.Entries) != 1 || g.Entries[0].Kind != EntryExternal {
		t.Fatalf("looked entries = %+v", g.Entries)
	}
}

func TestScanProduct(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	mkdirAllTest(t, filepath.Join(root, ".claude"))
	mkdirAllTest(t, filepath.Join(root, "product-skills", "made"))
	writeTestData(t, filepath.Join(root, "product-skills", "made", "SKILL.md"), "# Made\n")
	link := filepath.Join(root, ".claude", "skills", "made")
	mkdirAllTest(t, filepath.Dir(link))
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need a privilege on Windows")
	}
	if err := os.Symlink("../../product-skills/made", link); err != nil {
		t.Fatal(err)
	}
	scan, err := scanBed(t, root, nil).ScanSkills(t.Context(), ScanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	g := findSkillGroup(t, scan, "made")
	if g.Kind == GroupProduct || len(g.Entries) != 1 || g.Entries[0].Kind != EntryExternal {
		t.Fatalf("no product layer: %+v", g)
	}
	scan, err = scanBed(t, root, productLayer(t, root)).ScanSkills(t.Context(), ScanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	g = findSkillGroup(t, scan, "made")
	if g.Kind != GroupProduct || len(g.Entries) != 1 || g.Entries[0].Kind != EntryProduct ||
		g.Entries[0].Product != "Product" {
		t.Fatalf("product layer: %+v", g)
	}
}

func TestScanBroken(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	buildSkillFolders(t, root)
	scan, err := scanBed(t, root, productLayer(t, root)).ScanSkills(t.Context(), ScanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	g := findSkillGroup(t, scan, "gone")
	if g.Kind != GroupBroken || len(g.Entries) != 1 || g.Entries[0].Kind != EntryBroken {
		t.Fatalf("gone = %+v", g)
	}
}

func TestScanVendor(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	buildSkillFolders(t, root)
	scan, err := scanBed(t, root, productLayer(t, root)).ScanSkills(t.Context(), ScanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"synced", ".trash", ".system", "skills-cursor"} {
		g := findSkillGroup(t, scan, name)
		if g.Kind != GroupVendor || len(g.Entries) != 1 || g.Entries[0].Kind != EntryVendor {
			t.Errorf("%s = %+v", name, g)
		}
	}
}

func TestScanManaged(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	buildSkillFolders(t, root)
	scan, err := scanBed(t, root, productLayer(t, root)).ScanSkills(t.Context(), ScanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	g := findSkillGroup(t, scan, "held")
	if g.Kind != GroupManaged || len(g.Entries) != 1 || g.Entries[0].Kind != EntryManaged {
		t.Fatalf("held = %+v", g)
	}
}

func TestScanPointer(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	mkdirAllTest(t, filepath.Join(root, ".claude"))
	body := `---
name: docs
description: Docs pointer.
---

# docs

| Task | Command |
|---|---|
| Guide | ` + "`sling skills sling`" + ` |
| More | ` + "`sling skills sling/more.md`" + ` |
`
	writeTestData(t, filepath.Join(root, ".claude", "skills", "docs", "SKILL.md"), body)
	scan, err := scanBed(t, root, nil).ScanSkills(t.Context(), ScanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	g := findSkillGroup(t, scan, "docs")
	if g.Pointer != "sling" || len(g.Entries) != 1 || g.Entries[0].Pointer != "sling" || g.Entries[0].Name != "docs" {
		t.Fatalf("pointer = %+v", g)
	}
}

func TestScanTwice(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	for _, d := range []string{".claude", ".codex", ".omp/agent", ".config/opencode"} {
		mkdirAllTest(t, filepath.Join(root, filepath.FromSlash(d)))
	}
	writeSkill(t, root, ".claude/skills", "omponly", "same body")
	writeSkill(t, root, ".agents/skills", "omponly", "same body")
	writeSkill(t, root, ".claude/skills", "opencodedup", "same body")
	writeSkill(t, root, ".config/opencode/skills", "opencodedup", "same body")
	scan, err := scanBed(t, root, nil).ScanSkills(t.Context(), ScanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	omp := findSkillGroup(t, scan, "omponly")
	if slices.Contains(omp.Twice, harness.OMP) {
		t.Fatalf("OMP dedups: Twice = %v", omp.Twice)
	}
	oc := findSkillGroup(t, scan, "opencodedup")
	if !slices.Contains(oc.Twice, harness.OpenCode) {
		t.Fatalf("OpenCode Twice = %v, want opencode", oc.Twice)
	}
}

func TestScanWritesNothing(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	buildSkillFolders(t, root)
	home := filepath.Join(root, "toolbed")
	mkdirAllTest(t, home)
	writeTestData(t, filepath.Join(home, "toolbed.yaml"), "version: 1\ntools: {}\n")
	b, err := Open(t.Context(), Options{Home: home, UserHome: root, Layers: productLayer(t, root)})
	if err != nil {
		t.Fatal(err)
	}
	before := snapshotTree(t, root)
	if _, err := b.ScanSkills(t.Context(), ScanOptions{Project: true}); err != nil {
		t.Fatal(err)
	}
	after := snapshotTree(t, root)
	if len(before) != len(after) {
		t.Fatalf("scan changed the tree: %d files vs %d", len(before), len(after))
	}
	for p, h := range before {
		if after[p] != h {
			t.Fatalf("scan changed %s", p)
		}
	}
}

func TestScanProject(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	mkdirAllTest(t, filepath.Join(root, ".claude"))
	repo := filepath.Join(root, "repo")
	mkdirAllTest(t, filepath.Join(repo, ".git"))
	writeTestData(t, filepath.Join(repo, RepoFileName), "needs: []\n")
	writeSkill(t, repo, ".claude/skills", "projskill", "project body")
	home := filepath.Join(root, "toolbed")
	mkdirAllTest(t, home)
	b, err := Open(t.Context(), Options{Home: home, UserHome: root, WorkDir: repo})
	if err != nil {
		t.Fatal(err)
	}
	scan, err := b.ScanSkills(t.Context(), ScanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range scan.Groups {
		if g.Name == "projskill" {
			t.Fatalf("project skill found without Project: %+v", g)
		}
	}
	scan, err = b.ScanSkills(t.Context(), ScanOptions{Project: true})
	if err != nil {
		t.Fatal(err)
	}
	g := findSkillGroup(t, scan, "projskill")
	if g.Kind != GroupOneHarness || len(g.Entries) != 1 || g.Entries[0].Folder != filepath.Join(repo, ".claude", "skills") {
		t.Fatalf("projskill = %+v", g)
	}
}

func TestScanModTimeUTC(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	mkdirAllTest(t, filepath.Join(root, ".claude"))
	dir := filepath.Join(root, ".claude", "skills", "stamped")
	mkdirAllTest(t, dir)
	writeTestData(t, filepath.Join(dir, "SKILL.md"), "# Stamped\n")
	at := time.Date(2026, 12, 18, 1, 2, 3, 0, time.UTC)
	if err := os.Chtimes(dir, at, at); err != nil {
		t.Fatal(err)
	}
	scan, err := scanBed(t, root, nil).ScanSkills(t.Context(), ScanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	g := findSkillGroup(t, scan, "stamped")
	if len(g.Entries) != 1 || !g.Entries[0].ModTime.Equal(at) || g.Entries[0].ModTime.Location() != time.UTC {
		t.Fatalf("mod time = %v", g.Entries[0].ModTime)
	}
}

// buildSkillFolders turns testdata/skillfolders/machine.txt into folders,
// files, stubs, links, and placed records below root.
func buildSkillFolders(t *testing.T, root string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "skillfolders", "machine.txt"))
	if err != nil {
		t.Fatal(err)
	}
	dirs := map[string]string{
		"claude":   ".claude",
		"codex":    ".codex",
		"opencode": filepath.Join(".config", "opencode"),
		"omp":      filepath.Join(".omp", "agent"),
		"grok":     ".grok",
		"cursor":   ".cursor",
	}
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.Split(line, "\t")
		if len(parts) < 2 {
			t.Fatalf("machine.txt line %d: want tabs", i+1)
		}
		action := parts[0]
		arg := func(n int) string {
			if n >= len(parts) {
				return ""
			}
			return parts[n]
		}
		switch action {
		case "install":
			mkdirAllTest(t, filepath.Join(root, dirs[arg(1)]))
		case "folder":
			writeSkill(t, root, arg(1), arg(2), arg(3))
		case "stub":
			dir := filepath.Join(root, arg(1), arg(2))
			mkdirAllTest(t, dir)
			writeTestData(t, filepath.Join(dir, "SKILL.md"), "@"+filepath.Join(root, arg(3))+"\n")
		case "link":
			link := filepath.Join(root, arg(1), arg(2))
			mkdirAllTest(t, filepath.Dir(link))
			if runtime.GOOS == "windows" {
				t.Skip("symlinks need a privilege on Windows")
			}
			if err := os.Symlink(arg(3), link); err != nil {
				t.Fatal(err)
			}
		case "empty":
			mkdirAllTest(t, filepath.Join(root, arg(1), arg(2)))
		case "vendor":
			dir := filepath.Join(root, arg(1), arg(2))
			mkdirAllTest(t, dir)
			writeTestData(t, filepath.Join(dir, "SKILL.md"), "# Vendor\n")
		case "vendoronly":
			mkdirAllTest(t, filepath.Join(root, arg(1)))
		case "placed":
			link := filepath.Join(root, arg(1), arg(2))
			placed, err := harness.LoadPlaced(filepath.Join(root, "toolbed", "cache", "placed.json"))
			if err != nil {
				t.Fatal(err)
			}
			real, err := filepath.EvalSymlinks(link)
			if err != nil {
				t.Fatal(err)
			}
			placed.SetSkill(harness.PlacedSkill{Link: link, Target: real, Tool: "held", Skill: arg(2)})
			if err := placed.Save(); err != nil {
				t.Fatal(err)
			}
		default:
			t.Fatalf("machine.txt line %d: unknown action %q", i+1, action)
		}
	}
}

func mkdirAllTest(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
}

func writeTestData(t *testing.T, path, text string) {
	t.Helper()
	mkdirAllTest(t, filepath.Dir(path))
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func writeSkill(t *testing.T, root, folder, name, body string) {
	t.Helper()
	dir := filepath.Join(root, folder, name)
	mkdirAllTest(t, dir)
	writeTestData(t, filepath.Join(dir, "SKILL.md"), body+"\n")
}

func scanBed(t *testing.T, root string, layers []LayerFile) *Bed {
	t.Helper()
	home := filepath.Join(root, "toolbed")
	mkdirAllTest(t, home)
	b, err := Open(t.Context(), Options{Home: home, UserHome: root, Layers: layers})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func productLayer(t *testing.T, root string) []LayerFile {
	t.Helper()
	path := filepath.Join(t.TempDir(), "product.yaml")
	writeTestData(t, path, "version: 1\ntools: {}\n")
	return []LayerFile{{Name: LayerProduct, Label: "Product", Path: path,
		SkillsDir: filepath.Join(root, "product-skills")}}
}

func findSkillGroup(t *testing.T, scan SkillScan, name string) SkillGroup {
	t.Helper()
	for _, g := range scan.Groups {
		if g.Name == name {
			return g
		}
	}
	t.Fatalf("no group %q in %+v", name, scan.Groups)
	return SkillGroup{}
}

func snapshotTree(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		info, err := os.Lstat(p)
		if err != nil {
			return err
		}
		switch {
		case info.Mode()&os.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			out[rel] = "link:" + target
		case info.IsDir():
			out[rel] = "dir:" + info.Mode().String()
		default:
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			out[rel] = "file:" + string(data)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}
