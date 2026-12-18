package toolbed

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trebi-ai/agent-toolbed/harness"
	"github.com/trebi-ai/agent-toolbed/internal/fakebin"
)

type importAskRecord struct {
	q    Question
	opts []Option
}

type skillAsker struct {
	asked     []importAskRecord
	answers   map[string]string
	noConfirm bool
	onConfirm func(Question)
}

func (a *skillAsker) Confirm(_ context.Context, q Question) (bool, error) {
	if a.onConfirm != nil {
		a.onConfirm(q)
	}
	return !a.noConfirm, nil
}

func (a *skillAsker) Choose(_ context.Context, q Question, opts []Option) ([]string, error) {
	a.asked = append(a.asked, importAskRecord{q: q, opts: slices.Clone(opts)})
	if key := a.answers[q.Subject]; key != "" {
		return []string{key}, nil
	}
	for _, o := range opts {
		if o.Selected {
			return []string{o.Key}, nil
		}
	}
	return nil, nil
}

func (a *skillAsker) Secret(context.Context, Question) (string, error) { return "", nil }
func (a *skillAsker) OpenURL(context.Context, string) error            { return nil }

func openImportBed(t *testing.T, root, path string, asker Asker, layers []LayerFile) *Bed { //nolint:funcorder // test helper before the tests
	t.Helper()
	home := filepath.Join(root, "toolbed")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	b, err := Open(t.Context(), Options{Home: home, UserHome: root, Path: path, Asker: asker, Layers: layers})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func makeHarnesses(t *testing.T, root string, ids ...harness.ID) { //nolint:funcorder // test helper before the tests
	t.Helper()
	dirs := map[harness.ID]string{
		harness.Claude:   ".claude",
		harness.Codex:    ".codex",
		harness.OpenCode: ".config/opencode",
		harness.OMP:      ".omp/agent",
		harness.Grok:     ".grok",
		harness.Pi:       ".pi/agent",
		harness.Cursor:   ".cursor",
	}
	for _, id := range ids {
		if err := os.MkdirAll(filepath.Join(root, filepath.FromSlash(dirs[id])), 0o700); err != nil {
			t.Fatal(err)
		}
	}
}

func writeSkillAt(t *testing.T, root, folder, name, body string) string { //nolint:funcorder // test helper before the tests
	t.Helper()
	dir := filepath.Join(root, filepath.FromSlash(folder), name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func makeLinkAt(t *testing.T, target, link string) { //nolint:funcorder // test helper before the tests
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need a privilege on Windows")
	}
	if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

func TestImportSame(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	makeHarnesses(t, root, harness.Claude, harness.Codex)
	writeSkillAt(t, root, ".claude/skills", "same", "# Same\n")
	writeSkillAt(t, root, ".codex/skills", "same", "# Same\n")
	stubTarget := writeSkillAt(t, root, ".agents/skills", "stubbed", "# Stubbed\n")
	stubDir := filepath.Join(root, ".claude", "skills", "stubbed")
	if err := os.MkdirAll(stubDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stubDir, "SKILL.md"), []byte("@"+filepath.Join(stubTarget, "SKILL.md")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	b := openImportBed(t, root, "", yesAsker{}, nil)
	rep, err := b.ImportSkills(t.Context(), ImportSkillsOptions{Select: []string{"same", "stubbed"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Steps) != 2 {
		t.Fatalf("steps = %+v", rep.Steps)
	}
	for _, s := range rep.Steps {
		if s.Action != ImportOwn {
			t.Fatalf("step = %+v", s)
		}
	}
	store := filepath.Join(root, "toolbed", "skills")
	if got := readFile(t, filepath.Join(store, "same", "SKILL.md")); got != "# Same\n" {
		t.Fatalf("same store copy = %q", got)
	}
	if got := readFile(t, filepath.Join(store, "stubbed", "SKILL.md")); got != "# Stubbed\n" {
		t.Fatalf("stubbed store copy = %q", got)
	}
	for _, p := range []string{".claude/skills/same", ".codex/skills/same", ".claude/skills/stubbed"} {
		target := readLink(t, filepath.Join(root, filepath.FromSlash(p)))
		if target != filepath.Join(store, filepath.Base(p)) {
			t.Fatalf("%s -> %q", p, target)
		}
	}
	cfg := readFile(t, filepath.Join(root, "toolbed", "toolbed.yaml"))
	for _, name := range []string{"same", "stubbed"} {
		if !strings.Contains(cfg, "  "+name+":\n    skills: own\n") {
			t.Fatalf("config =\n%s", cfg)
		}
	}
}

func pointerBody() string { //nolint:funcorder // test helper before the tests
	return "---\nname: docs\ndescription: Docs pointer.\n---\n\n# docs\n\n| Task | Command |\n|---|---|\n| Guide | `sling skills sling` |\n"
}

func TestImportPointer(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	makeHarnesses(t, root, harness.Claude, harness.OpenCode, harness.OMP)
	writeSkillAt(t, root, ".claude/skills", "docs", pointerBody())
	d := fakebin.New(t)
	d.SkillCLI("sling", map[string]string{"docs": pointerBody()})
	b := openImportBed(t, root, d.Path(), yesAsker{}, nil)
	rep, err := b.ImportSkills(t.Context(), ImportSkillsOptions{Select: []string{"docs"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Steps) != 1 || rep.Steps[0].Action != ImportCommand || rep.Steps[0].Note != "same pointer text" {
		t.Fatalf("steps = %+v", rep.Steps)
	}
	cfg := readFile(t, filepath.Join(root, "toolbed", "toolbed.yaml"))
	if !strings.Contains(cfg, "--setup") || strings.Contains(cfg, "--export") || !strings.Contains(cfg, "sling") {
		t.Fatalf("config =\n%s", cfg)
	}
	if !strings.Contains(cfg, "docs:\n    skills: {command: [sling, skills, --setup, '{dir}']}") {
		t.Fatalf("config =\n%s", cfg)
	}
}

func TestImportPointerNoCLI(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	makeHarnesses(t, root, harness.Claude, harness.OpenCode, harness.OMP)
	writeSkillAt(t, root, ".claude/skills", "docs", pointerBody())
	b := openImportBed(t, root, "", yesAsker{}, nil)
	rep, err := b.ImportSkills(t.Context(), ImportSkillsOptions{Select: []string{"docs"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Steps) != 1 || rep.Steps[0].Action != ImportOwn || rep.Steps[0].Note == "" {
		t.Fatalf("steps = %+v", rep.Steps)
	}
}

func TestImportLocal(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	makeHarnesses(t, root, harness.Grok)
	target := writeSkillAt(t, root, "proj/skills", "looked", "# Looked\n")
	makeLinkAt(t, "../../proj/skills/looked", filepath.Join(root, ".grok", "skills", "looked"))
	b := openImportBed(t, root, "", yesAsker{}, nil)
	rep, err := b.ImportSkills(t.Context(), ImportSkillsOptions{Select: []string{"looked"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Steps) != 1 || rep.Steps[0].Action != ImportLocal || rep.Steps[0].Spec == nil ||
		rep.Steps[0].Spec.From != "local:~/proj/skills/looked" || !slices.Equal(rep.Steps[0].Spec.Harnesses, []harness.ID{harness.Grok}) {
		t.Fatalf("steps = %+v", rep.Steps)
	}
	cfg := readFile(t, filepath.Join(root, "toolbed", "toolbed.yaml"))
	if !strings.Contains(cfg, "local:~/proj/skills/looked") || !strings.Contains(cfg, "harnesses: [grok]") {
		t.Fatalf("config =\n%s", cfg)
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatal(err)
	}
}

func TestImportConflictKeep(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	makeHarnesses(t, root, harness.Claude, harness.Codex)
	writeSkillAt(t, root, ".claude/skills", "over", "# One\n")
	writeSkillAt(t, root, ".codex/skills", "over", "# Two\n")
	b := openImportBed(t, root, "", nil, nil)
	scan, err := b.ScanSkills(t.Context(), ScanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	g := findSkillGroup(t, scan, "over")
	hashTwo := ""
	for _, e := range g.Entries {
		if strings.HasPrefix(e.Hash, "sha256:") && e.Folder == filepath.Join(root, ".codex", "skills") {
			hashTwo = e.Hash
		}
	}
	rep, err := b.ImportSkills(t.Context(), ImportSkillsOptions{Select: []string{"over"},
		Decisions: map[string]SkillDecision{"over": {Choice: ChoiceKeep, Hash: hashTwo}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Steps) != 1 || rep.Steps[0].Action != ImportOwn {
		t.Fatalf("steps = %+v", rep.Steps)
	}
	if got := readFile(t, filepath.Join(root, "toolbed", "skills", "over", "SKILL.md")); got != "# Two\n" {
		t.Fatalf("kept content = %q", got)
	}
}

func twoHashFixture(t *testing.T) (string, string) { //nolint:funcorder // test helper before the tests
	t.Helper()
	root := t.TempDir()
	makeHarnesses(t, root, harness.Claude, harness.Codex)
	writeSkillAt(t, root, ".claude/skills", "over", "# One\n")
	writeSkillAt(t, root, ".codex/skills", "over", "# Two\n")
	return root, ""
}

func TestImportConflictBoth(t *testing.T) {
	t.Parallel()
	root, _ := twoHashFixture(t)
	b := openImportBed(t, root, "", nil, nil)
	scan, err := b.ScanSkills(t.Context(), ScanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	g := findSkillGroup(t, scan, "over")
	hashOne, hashTwo := "", ""
	for _, e := range g.Entries {
		if e.Folder == filepath.Join(root, ".claude", "skills") {
			hashOne = e.Hash
		} else {
			hashTwo = e.Hash
		}
	}
	rep, err := b.ImportSkills(t.Context(), ImportSkillsOptions{Select: []string{"over"},
		Decisions: map[string]SkillDecision{"over": {Choice: ChoiceBoth, Hash: hashOne, For: map[harness.ID]string{harness.Codex: hashTwo}}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Steps) != 1 || rep.Steps[0].Action != ImportVariant {
		t.Fatalf("steps = %+v", rep.Steps)
	}
	store := filepath.Join(root, "toolbed", "skills")
	if got := readFile(t, filepath.Join(store, "over", "SKILL.md")); got != "# One\n" {
		t.Fatalf("base = %q", got)
	}
	if got := readFile(t, filepath.Join(store, "over@codex", "SKILL.md")); got != "# Two\n" {
		t.Fatalf("variant = %q", got)
	}
	cfg := readFile(t, filepath.Join(root, "toolbed", "toolbed.yaml"))
	if !strings.Contains(cfg, "for: {codex: over@codex}") {
		t.Fatalf("config =\n%s", cfg)
	}
	if got := readLink(t, filepath.Join(root, ".codex", "skills", "over")); got != filepath.Join(store, "over@codex") {
		t.Fatalf("codex link = %q", got)
	}
	if got := readLink(t, filepath.Join(root, ".claude", "skills", "over")); got != filepath.Join(store, "over") {
		t.Fatalf("claude link = %q", got)
	}
}

func TestImportConflictBothNotOffered(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	makeHarnesses(t, root, harness.Claude, harness.OpenCode, harness.OMP, harness.Codex)
	writeSkillAt(t, root, ".claude/skills", "over", "# One\n")
	writeSkillAt(t, root, ".agents/skills", "over", "# Two\n")
	old := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	newer := time.Date(2021, 1, 1, 0, 0, 0, 0, time.UTC)
	_ = os.Chtimes(filepath.Join(root, ".claude", "skills", "over"), old, old)
	_ = os.Chtimes(filepath.Join(root, ".agents", "skills", "over"), newer, newer)
	asker := &skillAsker{}
	b := openImportBed(t, root, "", asker, nil)
	if _, err := b.ImportSkills(t.Context(), ImportSkillsOptions{Select: []string{"over"}}); err != nil {
		t.Fatal(err)
	}
	if len(asker.asked) == 0 || asker.asked[0].q.Kind != AskSkillConflict {
		t.Fatalf("questions = %+v", asker.asked)
	}
	for _, o := range asker.asked[0].opts {
		if o.Key == string(ChoiceBoth) {
			t.Fatalf("keep both offered: %+v", asker.asked[0].opts)
		}
	}
}

func TestImportConflictLeave(t *testing.T) {
	t.Parallel()
	root, _ := twoHashFixture(t)
	b := openImportBed(t, root, "", nil, nil)
	before := snapshotTree(t, root)
	rep, err := b.ImportSkills(t.Context(), ImportSkillsOptions{Select: []string{"over"},
		Decisions: map[string]SkillDecision{"over": {Choice: ChoiceLeave}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Steps) != 1 || rep.Steps[0].Action != ImportLeave {
		t.Fatalf("steps = %+v", rep.Steps)
	}
	after := snapshotTree(t, root)
	if len(before) != len(after) {
		t.Fatalf("leave changed the tree: %d vs %d", len(before), len(after))
	}
}

func TestImportOneHarness(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	makeHarnesses(t, root, harness.Grok)
	writeSkillAt(t, root, ".grok/skills", "solo", "# Solo\n")
	b := openImportBed(t, root, "", nil, nil)
	rep, err := b.ImportSkills(t.Context(), ImportSkillsOptions{Select: []string{"solo"},
		Decisions: map[string]SkillDecision{"solo": {Choice: ChoiceOnly}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Steps) != 1 || rep.Steps[0].Action != ImportOwn || !slices.Equal(rep.Steps[0].Spec.Harnesses, []harness.ID{harness.Grok}) {
		t.Fatalf("steps = %+v", rep.Steps)
	}
	cfg := readFile(t, filepath.Join(root, "toolbed", "toolbed.yaml"))
	if !strings.Contains(cfg, "harnesses: [grok]") {
		t.Fatalf("config =\n%s", cfg)
	}
}

func TestImportBroken(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	makeHarnesses(t, root, harness.Codex)
	link := filepath.Join(root, ".codex", "skills", "gone")
	makeLinkAt(t, "missing-target", link)
	b := openImportBed(t, root, "", nil, nil)
	rep, err := b.ImportSkills(t.Context(), ImportSkillsOptions{Select: []string{"gone"},
		Decisions: map[string]SkillDecision{}})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Steps) != 1 || rep.Steps[0].Action != ImportRemoveBroken {
		t.Fatalf("steps = %+v", rep.Steps)
	}
	if _, err := os.Lstat(link); !os.IsNotExist(err) {
		t.Fatalf("broken link stays: %v", err)
	}
	backups, err := b.SkillBackups(t.Context())
	if err != nil || len(backups) != 1 || len(backups[0].Entries) != 1 || backups[0].Entries[0].Kind != EntryBroken {
		t.Fatalf("backups = %+v, %v", backups, err)
	}
}

func productLayerAt(t *testing.T, root, tools string) []LayerFile { //nolint:funcorder // test helper before the tests
	t.Helper()
	path := filepath.Join(root, "product.yaml")
	text := "version: 1\ntools: {}\n"
	if tools != "{}\n" {
		text = "version: 1\ntools:\n" + tools
	}
	writeTestData(t, path, text)
	return []LayerFile{{Name: LayerProduct, Label: "Product", Path: path, SkillsDir: filepath.Join(root, "product-skills")}}
}

func TestImportProductLeave(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	makeHarnesses(t, root, harness.Claude)
	writeTestData(t, filepath.Join(root, "product-skills", "made", "SKILL.md"), "# Made\n")
	makeLinkAt(t, "../../product-skills/made", filepath.Join(root, ".claude", "skills", "made"))
	layers := productLayerAt(t, root, "{}\n")
	b := openImportBed(t, root, "", nil, layers)
	rep, err := b.ImportSkills(t.Context(), ImportSkillsOptions{Select: []string{"made"},
		Decisions: map[string]SkillDecision{}})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Steps) != 1 || rep.Steps[0].Action != ImportLeave || !strings.Contains(rep.Steps[0].Note, "Product") {
		t.Fatalf("steps = %+v", rep.Steps)
	}
}

func TestImportProductAdopt(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	makeHarnesses(t, root, harness.Claude)
	dir := filepath.Join(root, "product-skills", "made")
	writeTestData(t, filepath.Join(dir, "SKILL.md"), "# Made\n")
	link := filepath.Join(root, ".claude", "skills", "made")
	makeLinkAt(t, "../../product-skills/made", link)
	layers := productLayerAt(t, root, "  made:\n    skills: {from: \"local:"+filepath.ToSlash(dir)+"\"}\n")
	b := openImportBed(t, root, "", nil, layers)
	rep, err := b.ImportSkills(t.Context(), ImportSkillsOptions{Select: []string{"made"},
		Decisions: map[string]SkillDecision{}})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Steps) != 1 || rep.Steps[0].Action != ImportAdopt || rep.Config != nil {
		t.Fatalf("steps = %+v, config = %+v", rep.Steps, rep.Config)
	}
	placed, err := harness.LoadPlaced(filepath.Join(root, "toolbed", "cache", "placed.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := placed.Skill(link); !ok {
		t.Fatalf("the product link was not adopted: %+v", placed.Skills)
	}
	if got := readLink(t, link); got != dir {
		t.Fatalf("link target = %q, want %q", got, dir)
	}
	if got := readFile(t, filepath.Join(root, "product.yaml")); !strings.Contains(got, "local:") {
		t.Fatalf("product layer changed:\n%s", got)
	}
}

func TestImportDryRun(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	buildSkillFolders(t, root)
	layers := productLayer(t, root)
	home := filepath.Join(root, "toolbed")
	mkdirAllTest(t, home)
	before := snapshotTree(t, root)
	b := openImportBed(t, root, "", yesAsker{}, layers)
	_, err := b.ImportSkills(t.Context(), ImportSkillsOptions{DryRun: true,
		Decisions: map[string]SkillDecision{
			"conflict": {Choice: ChoiceKeep},
			"solo":     {Choice: ChoiceOnly},
			"looked":   {Choice: ChoiceOnly},
		}})
	if err != nil {
		t.Fatal(err)
	}
	after := snapshotTree(t, root)
	if len(before) != len(after) {
		t.Fatalf("dry run changed the tree: %d vs %d", len(before), len(after))
	}
	for p, h := range before {
		if after[p] != h {
			t.Fatalf("dry run changed %s", p)
		}
	}
}

func TestImportCanceled(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	makeHarnesses(t, root, harness.Claude, harness.Codex)
	writeSkillAt(t, root, ".claude/skills", "same", "# Same\n")
	writeSkillAt(t, root, ".codex/skills", "same", "# Same\n")
	b := openImportBed(t, root, "", &skillAsker{noConfirm: true}, nil)
	before := snapshotTree(t, root)
	_, err := b.ImportSkills(t.Context(), ImportSkillsOptions{Select: []string{"same"}})
	if !errors.Is(err, ErrCanceled) {
		t.Fatalf("err = %v, want ErrCanceled", err)
	}
	after := snapshotTree(t, root)
	if len(before) != len(after) {
		t.Fatalf("cancel changed the tree: %d vs %d", len(before), len(after))
	}
}

func TestImportNeedsAnswer(t *testing.T) {
	t.Parallel()
	root, _ := twoHashFixture(t)
	b := openImportBed(t, root, "", nil, nil)
	before := snapshotTree(t, root)
	_, err := b.ImportSkills(t.Context(), ImportSkillsOptions{Select: []string{"over"}})
	if !errors.Is(err, ErrNeedsAnswer) {
		t.Fatalf("err = %v, want ErrNeedsAnswer", err)
	}
	after := snapshotTree(t, root)
	if len(before) != len(after) {
		t.Fatalf("an unanswered import changed the tree: %d vs %d", len(before), len(after))
	}
}

func TestImportDecisions(t *testing.T) {
	t.Parallel()
	root, _ := twoHashFixture(t)
	asker := &skillAsker{}
	b := openImportBed(t, root, "", nil, nil)
	rep, err := b.ImportSkills(t.Context(), ImportSkillsOptions{Select: []string{"over"},
		Decisions: map[string]SkillDecision{"over": {Choice: ChoiceKeep}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Steps) != 1 || rep.Steps[0].Action != ImportOwn {
		t.Fatalf("steps = %+v", rep.Steps)
	}
	if len(asker.asked) != 0 {
		t.Fatalf("asked = %+v", asker.asked)
	}
	// No Asker, Decisions answers each question.
	root2, _ := twoHashFixture(t)
	b2 := openImportBed(t, root2, "", nil, nil)
	if _, err := b2.ImportSkills(t.Context(), ImportSkillsOptions{Select: []string{"over"},
		Decisions: map[string]SkillDecision{"over": {Choice: ChoiceKeep}}}); err != nil {
		t.Fatal(err)
	}
}

func TestImportBackupManifest(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	makeHarnesses(t, root, harness.Claude, harness.Codex)
	writeSkillAt(t, root, ".claude/skills", "same", "# Same\n")
	writeSkillAt(t, root, ".codex/skills", "same", "# Same\n")
	makeLinkAt(t, "missing", filepath.Join(root, ".codex", "skills", "gone"))
	now := time.Date(2026, 12, 18, 10, 15, 0, 0, time.UTC)
	b := openImportBed(t, root, "", nil, nil)
	rep, err := b.ImportSkills(t.Context(), ImportSkillsOptions{Select: []string{"same", "gone"},
		Decisions: map[string]SkillDecision{}, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Stamp != "20261218-101500" {
		t.Fatalf("stamp = %q", rep.Stamp)
	}
	manifestPath := filepath.Join(root, "toolbed", "backups", rep.Stamp, "skills", "manifest.json")
	if runtime.GOOS != "windows" {
		checkMode(t, manifestPath, 0o600)
	}
	backups, err := b.SkillBackups(t.Context())
	if err != nil || len(backups) != 1 {
		t.Fatalf("backups = %+v, %v", backups, err)
	}
	kinds := map[SkillEntryKind]int{}
	for _, e := range backups[0].Entries {
		kinds[e.Kind]++
		if _, err := os.Lstat(e.Backup); err != nil {
			t.Fatalf("backup of %s missing: %v", e.Path, err)
		}
	}
	if kinds[EntryFolder] != 2 || kinds[EntryBroken] != 1 {
		t.Fatalf("backup kinds = %+v", kinds)
	}
}

func TestImportChangedDuringRun(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	makeHarnesses(t, root, harness.Claude, harness.Codex)
	dir := writeSkillAt(t, root, ".claude/skills", "same", "# Same\n")
	writeSkillAt(t, root, ".codex/skills", "same", "# Same\n")
	asker := &skillAsker{onConfirm: func(Question) {
		_ = os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("# Changed\n"), 0o600)
	}}
	b := openImportBed(t, root, "", asker, nil)
	rep, err := b.ImportSkills(t.Context(), ImportSkillsOptions{Select: []string{"same"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Steps) != 1 || !strings.Contains(rep.Steps[0].Note, "changed") {
		t.Fatalf("steps = %+v", rep.Steps)
	}
	if got := readFile(t, filepath.Join(dir, "SKILL.md")); got != "# Changed\n" {
		t.Fatalf("the changed entry was touched: %q", got)
	}
	if _, err := os.Stat(filepath.Join(root, "toolbed", "toolbed.yaml")); err == nil {
		cfg := readFile(t, filepath.Join(root, "toolbed", "toolbed.yaml"))
		if strings.Contains(cfg, "same:") {
			t.Fatalf("a skipped step wrote the config:\n%s", cfg)
		}
	}
}

func TestUndoSkills(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	buildSkillFolders(t, root)
	layers := productLayer(t, root)
	home := filepath.Join(root, "toolbed")
	mkdirAllTest(t, home)
	writeTestData(t, filepath.Join(home, "toolbed.yaml"), "version: 1\ntools: {}\n# note\n")
	writeTestData(t, filepath.Join(home, "toolbed.lock"), "version: 1\ntools:\n  keep:\n    version: 1.0.0\n")
	beforeCfg := readFile(t, filepath.Join(home, "toolbed.yaml"))
	beforeLock := readFile(t, filepath.Join(home, "toolbed.lock"))
	before := treeState(t, root)
	b := openImportBed(t, root, "", &skillAsker{}, layers)
	rep, err := b.ImportSkills(t.Context(), ImportSkillsOptions{
		Decisions: map[string]SkillDecision{
			"conflict": {Choice: ChoiceKeep},
			"solo":     {Choice: ChoiceOnly},
			"looked":   {Choice: ChoiceOnly},
			"made":     {Choice: ChoiceLeave},
		}})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Stamp == "" {
		t.Fatal("no stamp")
	}
	undo, err := b.UndoSkills(t.Context(), rep.Stamp, UndoOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !undo.Config || !undo.Lock {
		t.Fatalf("undo = %+v", undo)
	}
	if got := readFile(t, filepath.Join(home, "toolbed.yaml")); got != beforeCfg {
		t.Fatalf("config after undo =\n%s\nwant\n%s", got, beforeCfg)
	}
	if got := readFile(t, filepath.Join(home, "toolbed.lock")); got != beforeLock {
		t.Fatalf("lock after undo =\n%s\nwant\n%s", got, beforeLock)
	}
	after := treeState(t, root)
	for p, h := range before {
		if after[p] != h {
			t.Errorf("tree %s = %q, want %q", p, after[p], h)
		}
	}
	for p, h := range after {
		if before[p] != h {
			t.Errorf("undo left %s = %q", p, h)
		}
	}
}

func TestUndoSkipsChangedConfig(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	makeHarnesses(t, root, harness.Claude, harness.Codex)
	writeSkillAt(t, root, ".claude/skills", "same", "# Same\n")
	writeSkillAt(t, root, ".codex/skills", "same", "# Same\n")
	b := openImportBed(t, root, "", yesAsker{}, nil)
	rep, err := b.ImportSkills(t.Context(), ImportSkillsOptions{Select: []string{"same"}})
	if err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(root, "toolbed", "toolbed.yaml")
	writeTestData(t, cfgPath, readFile(t, cfgPath)+"# changed\n")
	changed := readFile(t, cfgPath)
	undo, err := b.UndoSkills(t.Context(), rep.Stamp, UndoOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if undo.Config || len(undo.Skipped) == 0 {
		t.Fatalf("undo = %+v", undo)
	}
	found := false
	for _, s := range undo.Skipped {
		if strings.Contains(s, "toolbed.yaml changed after the import; the backup is") {
			found = true
		}
	}
	if !found {
		t.Fatalf("skipped = %+v", undo.Skipped)
	}
	if got := readFile(t, cfgPath); got != changed {
		t.Fatalf("config was replaced: %q", got)
	}
}

func TestUndoSkipsTakenPath(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	makeHarnesses(t, root, harness.Claude, harness.Codex)
	writeSkillAt(t, root, ".claude/skills", "same", "# Same\n")
	writeSkillAt(t, root, ".codex/skills", "same", "# Same\n")
	b := openImportBed(t, root, "", yesAsker{}, nil)
	rep, err := b.ImportSkills(t.Context(), ImportSkillsOptions{Select: []string{"same"}})
	if err != nil {
		t.Fatal(err)
	}
	taken := filepath.Join(root, ".claude", "skills", "same")
	if err := os.RemoveAll(taken); err != nil {
		t.Fatal(err)
	}
	writeTestData(t, filepath.Join(taken, "SKILL.md"), "# Mine\n")
	undo, err := b.UndoSkills(t.Context(), rep.Stamp, UndoOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(undo.Skipped, func(s string) bool { return strings.Contains(s, taken) }) {
		t.Fatalf("skipped = %+v", undo.Skipped)
	}
	if slices.Contains(undo.Restored, taken) {
		t.Fatalf("restored = %+v", undo.Restored)
	}
	if got := readFile(t, filepath.Join(taken, "SKILL.md")); got != "# Mine\n" {
		t.Fatalf("taken path changed: %q", got)
	}
}

func TestUndoUnknownStamp(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	b := openImportBed(t, root, "", yesAsker{}, nil)
	if _, err := b.UndoSkills(t.Context(), "nope", UndoOptions{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestImportSkillsNoRealHome(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	buildSkillFolders(t, root)
	layers := productLayer(t, root)
	b := openImportBed(t, root, "", &skillAsker{}, layers)
	rep, err := b.ImportSkills(t.Context(), ImportSkillsOptions{
		Decisions: map[string]SkillDecision{
			"conflict": {Choice: ChoiceKeep},
			"solo":     {Choice: ChoiceOnly},
			"looked":   {Choice: ChoiceOnly},
			"made":     {Choice: ChoiceLeave},
		}})
	if err != nil {
		t.Fatal(err)
	}
	inside := func(p string) bool {
		rel, err := filepath.Rel(root, p)
		return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
	}
	if !inside(rep.Backup) {
		t.Fatalf("backup outside temp: %q", rep.Backup)
	}
	if rep.Config != nil && !inside(rep.Config.File) {
		t.Fatalf("config outside temp: %q", rep.Config.File)
	}
	if rep.Sync != nil {
		for _, r := range rep.Sync.Skills {
			for _, l := range r.Links {
				if !inside(l.Link) || !inside(l.Target) {
					t.Fatalf("link outside temp: %+v", l)
				}
			}
		}
	}
	backups, err := b.SkillBackups(t.Context())
	if err != nil || len(backups) != 1 {
		t.Fatalf("backups = %+v, %v", backups, err)
	}
	m := backups[0]
	for _, p := range []string{m.Config, m.Lock} {
		if !inside(p) {
			t.Fatalf("manifest path outside temp: %q", p)
		}
	}
	for _, e := range m.Entries {
		if !inside(e.Path) || !inside(e.Backup) {
			t.Fatalf("entry outside temp: %+v", e)
		}
	}
	for _, l := range m.Links {
		if !inside(l) {
			t.Fatalf("manifest link outside temp: %q", l)
		}
	}
}

// treeState gives the files and links below root, except the backups and the
// machine state.
func treeState(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		slash := filepath.ToSlash(rel)
		if strings.HasPrefix(slash, "toolbed/backups") || slash == "toolbed/cache/machine.json" ||
			strings.HasPrefix(slash, "toolbed/cache/") && strings.HasSuffix(slash, ".lock") {
			return nil
		}
		if d.IsDir() {
			return nil
		}
		info, err := os.Lstat(p)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			out[slash] = "link:" + target
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		out[slash] = "file:" + string(data)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestImportExternalFileLink(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	makeHarnesses(t, root, harness.Claude)
	external := filepath.Join(t.TempDir(), "SKILL.md")
	if err := os.WriteFile(external, []byte("# Linked\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, ".claude", "skills", "linked")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	makeLinkAt(t, external, filepath.Join(dir, "SKILL.md"))
	b := openImportBed(t, root, "", yesAsker{}, nil)
	rep, err := b.ImportSkills(t.Context(), ImportSkillsOptions{Select: []string{"linked"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Steps) != 1 || rep.Steps[0].Action != ImportOwn {
		t.Fatalf("steps = %+v", rep.Steps)
	}
	stored := filepath.Join(root, "toolbed", "skills", "linked", "SKILL.md")
	if st, err := os.Lstat(stored); err != nil || !st.Mode().IsRegular() {
		t.Fatalf("stored SKILL.md is not a regular file: %v %v", st, err)
	}
	if got := readFile(t, stored); got != "# Linked\n" {
		t.Fatalf("stored copy = %q", got)
	}
	if target := readLink(t, filepath.Join(dir)); target != filepath.Join(root, "toolbed", "skills", "linked") {
		t.Fatalf("placed link = %q", target)
	}
}
