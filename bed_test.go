package toolbed

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"flag"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/trebi-ai/agent-toolbed/harness"
	"github.com/trebi-ai/agent-toolbed/internal/fakebin"
)

var update = flag.Bool("update", false, "write the golden files")

// fakeMachine has a fake Homebrew with jq, imagemagick and rg, a user home,
// and a home of the tool. No real manager runs.
type fakeMachine struct {
	t      *testing.T
	root   string
	bin    *fakebin.Dir
	prefix string
	home   string
	user   string
	path   []string
	mise   string
	// miseBin holds the fake mise. It is not on PATH, so no test finds it
	// as a manager of the user.
	miseBin *fakebin.Dir
}

// noNetwork fails each request, so no test reaches the network.
type noNetwork struct{ t *testing.T }

const fakeBrewJSON = `{"formulae":[
 {"name":"imagemagick","installed":[{"version":"7.1.1-41"}]},
 {"name":"jq","installed":[{"version":"1.7.1"}]},
 {"name":"rg","installed":[{"version":"14.1.0"}]}]}`

func TestAdd(t *testing.T) {
	t.Parallel()
	t.Run("a copy is present", func(t *testing.T) {
		t.Parallel()
		m := newFakeMachine(t)
		ch, err := m.open(Options{}).Add(t.Context(), "imagemagick", AddOptions{})
		if err != nil {
			t.Fatal(err)
		}
		cfg := readFile(t, filepath.Join(m.home, "toolbed.yaml"))
		lock, err := LoadLock(filepath.Join(m.home, "toolbed.lock"))
		if err != nil {
			t.Fatal(err)
		}
		e, _ := lock.Entry("imagemagick")
		slices.Sort(e.Bins)
		if !strings.Contains(cfg, "  imagemagick:\n") || e.Version != "7.1.1-41" || !slices.Equal(e.Bins, []string{"convert", "magick"}) {
			t.Fatalf("config %q, lock %+v", cfg, e)
		}
		if len(ch.Lock) != 1 || ch.Lock[0].Manager != "brew" || !ch.Changed {
			t.Fatalf("change = %+v", ch)
		}
	})
	t.Run("no copy", func(t *testing.T) {
		t.Parallel()
		m := newFakeMachine(t)
		ch, err := m.open(Options{}).Add(t.Context(), "sling", AddOptions{From: "github:slingdata-io/sling-cli", NoInstall: true})
		if err != nil {
			t.Fatal(err)
		}
		if len(ch.Notes) != 1 || !strings.Contains(ch.Notes[0], "sync") || len(ch.Lock) != 0 {
			t.Fatalf("change = %+v", ch)
		}
		if _, err := os.Stat(filepath.Join(m.home, "toolbed.lock")); err == nil {
			if l, _ := LoadLock(filepath.Join(m.home, "toolbed.lock")); len(l.Tools) != 0 {
				t.Fatalf("lock = %+v", l.Tools)
			}
		}
	})
	t.Run("no copy installs", func(t *testing.T) {
		t.Parallel()
		m := newFakeMachine(t)
		m.fakeMise(fakeMiseLock)
		m.miseBin.File("cmd.github-slingdata-io-sling-cli", "sling")
		ch, err := m.open(Options{}).Add(t.Context(), "sling", AddOptions{From: "github:slingdata-io/sling-cli"})
		if err != nil {
			t.Fatal(err)
		}
		if ch.Sync == nil || len(ch.Sync.Results) != 1 || ch.Sync.Results[0].Step.Action != ActionInstall || ch.Sync.Results[0].Err != nil {
			t.Fatalf("change = %+v, sync %+v", ch, ch.Sync)
		}
		if m.out("installs") != "github:slingdata-io/sling-cli@1.6.8\n" || !strings.Contains(m.out("mise.argv"), "lock --platform") {
			t.Fatalf("mise calls = %q", m.out("mise.argv"))
		}
		lock, err := LoadLock(filepath.Join(m.home, "toolbed.lock"))
		if err != nil {
			t.Fatal(err)
		}
		if e, _ := lock.Entry("sling"); e.Version != "1.6.8" || len(e.Assets) != 2 {
			t.Fatalf("lock entry = %+v", e)
		}
	})
	t.Run("auto install off", func(t *testing.T) {
		t.Parallel()
		m := newFakeMachine(t)
		m.fakeMise(fakeMiseLock)
		m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\nauto_install: false\ntools:\n")
		ch, err := m.open(Options{}).Add(t.Context(), "sling", AddOptions{From: "github:slingdata-io/sling-cli"})
		if err != nil {
			t.Fatal(err)
		}
		if ch.Sync != nil || m.out("mise.argv") != "" || len(ch.Notes) != 1 {
			t.Fatalf("change = %+v, mise calls %q", ch, m.out("mise.argv"))
		}
	})
	t.Run("project file", func(t *testing.T) {
		t.Parallel()
		m := newFakeMachine(t)
		r := m.repo()
		ch, err := m.open(Options{WorkDir: filepath.Join(r)}).Add(t.Context(), "jq", AddOptions{ProjectFile: true})
		if err != nil {
			t.Fatal(err)
		}
		if got := readFile(t, filepath.Join(r, RepoFileName)); got != "needs: [jq]\n" || ch.File != filepath.Join(r, RepoFileName) {
			t.Fatalf("repository file %q, change %+v", got, ch)
		}
		if _, err := os.Stat(filepath.Join(m.home, "toolbed.yaml")); err == nil {
			t.Fatal("--project-file wrote the user file")
		}
	})
	t.Run("project file outside a repository", func(t *testing.T) {
		t.Parallel()
		m := newFakeMachine(t)
		_, err := m.open(Options{WorkDir: m.root}).Add(t.Context(), "jq", AddOptions{ProjectFile: true})
		if !errors.Is(err, ErrNoRepository) {
			t.Fatalf("err = %v, want ErrNoRepository", err)
		}
	})
	t.Run("dry run", func(t *testing.T) {
		t.Parallel()
		m := newFakeMachine(t)
		ch, err := m.open(Options{DryRun: true}).Add(t.Context(), "jq", AddOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(m.home); err == nil {
			t.Fatal("a dry run wrote the home")
		}
		if string(ch.Before) != emptyConfig || string(ch.After) != emptyConfig+"  jq:\n" || len(ch.Lock) != 1 {
			t.Fatalf("change = %q %q %+v", ch.Before, ch.After, ch.Lock)
		}
	})
	t.Run("read-only", func(t *testing.T) {
		t.Parallel()
		m := newFakeMachine(t)
		if _, err := m.open(Options{ReadOnly: true}).Add(t.Context(), "jq", AddOptions{}); !errors.Is(err, ErrReadOnly) {
			t.Fatalf("err = %v, want ErrReadOnly", err)
		}
	})
}

func TestRemoveNeverUninstalls(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	if _, err := m.open(Options{}).Add(t.Context(), "jq", AddOptions{}); err != nil {
		t.Fatal(err)
	}
	ch, err := m.open(Options{}).Remove(t.Context(), "jq", RemoveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(m.bin.Path(), ".out", "uninstalled")); err == nil {
		t.Fatal("remove ran brew uninstall")
	}
	if len(ch.Lock) != 1 || ch.Lock[0].To != "" {
		t.Fatalf("change = %+v, want the lock entry removed", ch)
	}
	if _, err := os.Stat(filepath.Join(m.prefix, "bin", "jq")); err != nil {
		t.Fatal("the copy is gone")
	}
}

func TestRemoveKeepsLockOfOtherLayer(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	r := m.repo()
	m.write(filepath.Join(r, RepoFileName), "needs: [jq]\n")
	if _, err := m.open(Options{WorkDir: r}).Add(t.Context(), "jq", AddOptions{}); err != nil {
		t.Fatal(err)
	}
	ch, err := m.open(Options{WorkDir: r}).Remove(t.Context(), "jq", RemoveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(ch.Lock) != 0 {
		t.Fatalf("the repository file names jq, but the lock entry went: %+v", ch)
	}
}

func TestRemoveOtherLayer(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	r := m.repo()
	m.write(filepath.Join(r, RepoFileName), "needs: [jq]\n")
	_, err := m.open(Options{WorkDir: r}).Remove(t.Context(), "jq", RemoveOptions{})
	if !errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), "--project-file") {
		t.Fatalf("err = %v, want ErrNotFound with the --project-file hint", err)
	}
	if _, err := m.open(Options{WorkDir: r}).Remove(t.Context(), "jq", RemoveOptions{ProjectFile: true}); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(r, RepoFileName)); got != "needs: []\n" {
		t.Fatalf("repository file = %q", got)
	}
}

func TestListJSON(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	m.write(filepath.Join(m.home, "toolbed.yaml"), `version: 1
tools:
  jq:
  sling:
    from: github:slingdata-io/sling-cli
    state: {path: ~/.sling, skip: [bin, logs]}
  imagemagick:
  nats:
`)
	m.write(filepath.Join(m.home, "toolbed.lock"), `version: 1
tools:
  imagemagick:
    version: 7.1.1-41
    source: system
    bins: [magick, convert]
`)
	m.write(filepath.Join(m.home, "layers", "product.yaml"), "version: 1\ntools:\n  rg:\n")
	rows, err := m.open(Options{}).List(t.Context(), ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	got, err := json.MarshalIndent(rows, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = bytes.ReplaceAll(got, []byte(m.root), []byte("$TMP"))
	golden := filepath.Join("testdata", "list.golden.json")
	if *update {
		if err := os.WriteFile(golden, append(got, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if want := readFile(t, golden); string(got)+"\n" != want {
		t.Fatalf("List =\n%s\nwant\n%s", got, want)
	}
}

func TestListNeeds(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	needs := m.write(filepath.Join(m.root, "ws", "needs.yaml"), "needs: [rg]\n")
	m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ntools:\n  jq:\n")
	rows, err := m.open(Options{Needs: []string{needs}}).List(t.Context(), ListOptions{Needs: needs})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Name != "rg" || rows[0].Layer != LayerNeeds || rows[0].Status != StatusPresent {
		t.Fatalf("rows = %+v", rows)
	}
}

func TestWhich(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ntools:\n  jq:\n  sling:\n  imagemagick:\n")
	m.write(filepath.Join(m.home, "toolbed.lock"), "version: 1\ntools:\n  imagemagick:\n    version: 7.1.1-41\n    source: system\n    bins: [magick, convert]\n")
	b := m.open(Options{})
	tests := []struct {
		command string
		want    Which
	}{
		{"jq", Which{Command: "jq", Version: "1.7.1", Manager: "brew", Package: "jq", Declared: true, Layer: LayerYours, Tool: "jq", Status: StatusPresent}},
		{"rg", Which{Command: "rg", Version: "14.1.0", Manager: "brew", Package: "rg", Status: StatusNotDeclared}},
		{"nope", Which{Command: "nope", Status: StatusNotDeclared}},
		{"sling", Which{Command: "sling", Declared: true, Layer: LayerYours, Tool: "sling", Status: StatusMissing}},
		{"convert", Which{Command: "convert", Version: "7.1.1-41", Manager: "brew", Package: "imagemagick", Declared: true,
			Layer: LayerYours, Tool: "imagemagick", Source: "system", Status: StatusPresent}},
	}
	for _, tt := range tests {
		got, err := b.Which(t.Context(), tt.command)
		if err != nil {
			t.Fatal(err)
		}
		if tt.want.Version != "" && (len(got.Copies) != 1 || got.Path != filepath.Join(m.prefix, "bin", tt.command)) {
			t.Errorf("%s: copies %+v, path %q", tt.command, got.Copies, got.Path)
		}
		got.Copies, got.Path = nil, ""
		if !reflect.DeepEqual(got, tt.want) {
			t.Errorf("Which(%s) =\n%+v\nwant\n%+v", tt.command, got, tt.want)
		}
	}
}

func TestBedPlacedLock(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	b := m.open(Options{})
	start := make(chan struct{})
	errs := make(chan error, 2)
	for _, link := range []string{"/links/a", "/links/b"} {
		go func() {
			<-start
			p, save, err := b.Placed(t.Context())
			if err != nil {
				errs <- err
				return
			}
			p.SetSkill(harness.PlacedSkill{Link: link, Target: "/store/a", Tool: "tool", Skill: "a"})
			errs <- save()
		}()
	}
	close(start)
	for range 2 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	p, err := harness.LoadPlaced(b.Home().Placed())
	if err != nil {
		t.Fatal(err)
	}
	for _, link := range []string{"/links/a", "/links/b"} {
		if _, ok := p.Skill(link); !ok {
			t.Errorf("placed record misses %s: %+v", link, p.Skills)
		}
	}
}

func TestBedFacts(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	if err := os.MkdirAll(filepath.Join(m.user, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	b := m.open(Options{})
	if !b.Facts().Installed(harness.Claude) {
		t.Fatal("Facts does not see the claude folder")
	}
}

func TestIncludeLayerOrder(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ninclude: [inc.yaml]\ntools:\n  gh:\n    version_match: exact\n")
	m.write(filepath.Join(m.home, "inc.yaml"), "version: 1\ntools:\n  gh:\n    from: aqua:cli/cli\n")
	b := m.open(Options{})
	d, ok := b.Set().Lookup("gh")
	if !ok {
		t.Fatal("gh is not in the set")
	}
	if d.Layer != LayerYours || d.Spec.VersionMatch != MatchExact || d.Spec.From != "aqua:cli/cli" {
		t.Fatalf("gh = %+v", d)
	}
	if !slices.Contains(d.Layers, LayerInclude) {
		t.Fatalf("Layers = %q, want the include layer", d.Layers)
	}
	layers := b.Set().Layers()
	if len(layers) < 2 || layers[0].Name != LayerYours || layers[1].Name != LayerInclude {
		t.Fatalf("layers = %+v, want yours then include", layers)
	}
}

func TestIncludeMissingFile(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ninclude: [missing.yaml]\ntools:\n")
	b := m.open(Options{})
	rep, err := b.Doctor(t.Context(), DoctorOptions{})
	if err != nil {
		t.Fatal(err)
	}
	fs := slices.DeleteFunc(slices.Clone(rep.Findings), func(f Finding) bool { return f.Area != "Includes" || f.Level != LevelProblem })
	if len(fs) != 1 {
		t.Fatalf("include problems = %+v", rep.Findings)
	}
}

func TestIncludeCycle(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ninclude: [a.yaml]\ntools:\n")
	m.write(filepath.Join(m.home, "a.yaml"), "version: 1\ninclude: [b.yaml]\n")
	m.write(filepath.Join(m.home, "b.yaml"), "version: 1\ninclude: [a.yaml]\n")
	b := m.open(Options{})
	rep, err := b.Doctor(t.Context(), DoctorOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var notes []Finding
	for _, f := range rep.Findings {
		if f.Area == "Includes" && f.Level == LevelNote {
			notes = append(notes, f)
		}
	}
	if len(notes) != 1 || !strings.Contains(notes[0].Text, "cycle") {
		t.Fatalf("include notes = %+v", notes)
	}
}

func TestRemoveFromInclude(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	m.write(filepath.Join(m.user, "dotfiles", "toolbed.yaml"), "version: 1\ntools:\n  gh:\n")
	m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ninclude: [~/dotfiles/toolbed.yaml]\ntools:\n")
	b := m.open(Options{})
	_, err := b.Remove(t.Context(), "gh", RemoveOptions{})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("Remove error = %v, want ErrNotFound", err)
	}
	want := "toolbed: not found: gh is in the include ~/dotfiles/toolbed.yaml, which this command does not change"
	if err.Error() != want {
		t.Fatalf("error = %q, want %q", err, want)
	}
}

func TestNeedsNamesInConfig(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\nneeds: [gh]\ntools:\n")
	prod := m.write(filepath.Join(m.root, "product.yaml"), "version: 1\ntools:\n  gh:\n    from: github:cli/cli\n")
	b := m.open(Options{Layers: []LayerFile{{Name: LayerProduct, Label: "Product", Path: prod}}})
	d, ok := b.Set().Lookup("gh")
	if !ok || d.Spec.From != "github:cli/cli" {
		t.Fatalf("gh = %+v, want the product source", d)
	}
}

// TestRepoSourceNeedsTrust pins that the from of a repository file counts
// only after the trust of the repository, and that a needs file keeps its
// from. The machine has no copy of jq.
func TestRepoSourceNeedsTrust(t *testing.T) {
	t.Parallel()
	const source = "github:jqlang/jq@1.7.1"
	repoFile := "needs: [jq]\ntools:\n  jq:\n    from: \"" + source + "\"\n"
	tests := []struct {
		name  string
		trust bool
		needs string
		want  Step
	}{
		{"no trust record", false, "", Step{Tool: "jq", Action: ActionNoSource,
			Note: "no source: this repository names one that is not trusted. Run: toolbed trust"}},
		{"a trusted repository", true, "", Step{Tool: "jq", Action: ActionNoSource, Source: source,
			Note: "no version in the lock: run `toolbed lock jq` on a machine that has it"}},
		{"a needs file with the same from", false, repoFile, Step{Tool: "jq", Action: ActionNoSource, Source: source,
			Note: "no version in the lock: run `toolbed lock jq` on a machine that has it"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			m := newFakeMachine(t)
			m.path = m.path[:1] // no copy of jq on this machine
			root := m.repo()
			m.write(filepath.Join(root, RepoFileName), repoFile)
			o := Options{WorkDir: root}
			if tt.needs != "" {
				o.Needs = []string{m.write(filepath.Join(m.root, "ws", "needs.yaml"), tt.needs)}
			}
			if tt.trust {
				tr, err := LoadTrust(filepath.Join(m.home, "trust.json"))
				if err != nil {
					t.Fatal(err)
				}
				tr.Set(TrustedRepo{Root: root, Skills: map[string]SkillSource{}, Tools: map[string]Source{"jq": source}, At: testTime()})
				if err := tr.Save(); err != nil {
					t.Fatal(err)
				}
			}
			plan, err := m.open(o).Plan(t.Context(), SyncOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if len(plan.Steps) != 1 || !equalStep(plan.Steps[0], tt.want) {
				t.Fatalf("steps = %+v, want %+v", plan.Steps, tt.want)
			}
		})
	}
}

func TestRemoveToolSkillLinks(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	installHarnesses(t, m, harness.Claude, harness.Codex)
	m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ntools:\n  report-style:\n    skills: own\n")
	m.write(filepath.Join(m.home, "skills", "report-style", "SKILL.md"), "# Own\n")
	if _, err := m.open(Options{}).Sync(t.Context(), SyncOptions{}); err != nil {
		t.Fatal(err)
	}
	claudeLink := filepath.Join(m.user, ".claude", "skills", "report-style")
	codexLink := filepath.Join(m.user, ".codex", "skills", "report-style")
	if _, err := os.Lstat(claudeLink); err != nil {
		t.Fatal(err)
	}
	userDir := filepath.Join(m.user, ".agents", "skills", "report-style")
	m.write(filepath.Join(userDir, "SKILL.md"), "# User\n")
	ch, err := m.open(Options{}).Remove(t.Context(), "report-style", RemoveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !ch.Changed {
		t.Fatal("Remove changed nothing")
	}
	for _, p := range []string{claudeLink, codexLink} {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Fatalf("the link %s stays: %v", p, err)
		}
	}
	if got := readFile(t, filepath.Join(userDir, "SKILL.md")); got != "# User\n" {
		t.Fatalf("the user entry = %q", got)
	}
	backups, err := filepath.Glob(filepath.Join(m.home, "backups", "*", "skills", "report-style", "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	if len(backups) != 1 {
		t.Fatalf("own copy backups = %v", backups)
	}
	if _, err := os.Lstat(filepath.Join(m.home, "skills", "report-style")); !os.IsNotExist(err) {
		t.Fatalf("the own store copy stays: %v", err)
	}
}

func TestRemoveSkillsOnly(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	installHarnesses(t, m, harness.Claude)
	m.write(filepath.Join(m.home, "toolbed.yaml"), `version: 1
tools:
  jq:
    from: system
    skills: {from: "local:~/notes/skills/notes"}
`)
	m.write(filepath.Join(m.home, "toolbed.lock"), "version: 1\ntools:\n  jq:\n    version: 1.7.1\n    bins: [jq]\n")
	m.write(filepath.Join(m.user, "notes", "skills", "notes", "SKILL.md"), "# Notes\n")
	if _, err := m.open(Options{}).Sync(t.Context(), SyncOptions{}); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(m.user, ".claude", "skills", "notes")
	if _, err := os.Lstat(link); err != nil {
		t.Fatal(err)
	}
	ch, err := m.open(Options{}).Remove(t.Context(), "jq", RemoveOptions{Skills: true})
	if err != nil {
		t.Fatal(err)
	}
	if !ch.Changed {
		t.Fatal("Remove Skills changed nothing")
	}
	text := readFile(t, filepath.Join(m.home, "toolbed.yaml"))
	if !strings.Contains(text, "jq:") || !strings.Contains(text, "from: system") || strings.Contains(text, "skills:") {
		t.Fatalf("config after Remove --skills:\n%s", text)
	}
	if _, err := os.Lstat(link); !os.IsNotExist(err) {
		t.Fatalf("the skill link stays: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(m.home, "skills", "notes")); !os.IsNotExist(err) {
		t.Fatalf("the store copy stays: %v", err)
	}
	d, ok := m.open(Options{}).Set().Lookup("jq")
	if !ok || d.Spec.Skills != nil || d.Spec.From != "system" {
		t.Fatalf("jq after Remove --skills = %+v, %v", d, ok)
	}
}

func (m *fakeMachine) exe(p string) {
	m.t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		m.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
		m.t.Fatal(err)
	}
}

func (m *fakeMachine) symlink(target, p string) {
	m.t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		m.t.Fatal(err)
	}
	if err := os.Symlink(target, p); err != nil {
		m.t.Fatal(err)
	}
}

func (m *fakeMachine) write(p, text string) string {
	m.t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		m.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		m.t.Fatal(err)
	}
	return p
}

func (m *fakeMachine) open(o Options) *Bed {
	m.t.Helper()
	o.Home, o.UserHome = m.home, m.user
	o.Path = strings.Join(m.path, string(os.PathListSeparator))
	o.Mise = cmp.Or(o.Mise, m.mise)
	o.Platform = cmp.Or(o.Platform, DarwinARM64)
	if o.HTTPClient == nil {
		o.HTTPClient = &http.Client{Transport: noNetwork{m.t}}
	}
	b, err := Open(m.t.Context(), o)
	if err != nil {
		m.t.Fatal(err)
	}
	return b
}

// fakeMise puts a fake mise on the machine, off PATH. See fakebin.Dir.Mise.
func (m *fakeMachine) fakeMise(lock string) {
	m.t.Helper()
	m.miseBin = fakebin.New(m.t)
	m.mise = m.miseBin.Mise(lock)
}

// out reads a file of .out of the fake programs or of the fake mise, or
// empty.
func (m *fakeMachine) out(name string) string {
	b, _ := os.ReadFile(filepath.Join(m.bin.Path(), ".out", name)) // missing is empty
	if len(b) == 0 && m.miseBin != nil {
		b, _ = os.ReadFile(filepath.Join(m.miseBin.Path(), ".out", name)) // missing is empty
	}
	return string(b)
}

func (n noNetwork) RoundTrip(r *http.Request) (*http.Response, error) {
	n.t.Errorf("a test made an HTTP request: %s", r.URL)
	return nil, errors.New("no network in tests")
}

// repo makes a repository under the user home and gives its root.
func (m *fakeMachine) repo() string {
	r := filepath.Join(m.user, "src", "app")
	m.write(filepath.Join(r, ".git", "HEAD"), "ref: refs/heads/main\n")
	return r
}

func TestAddProbesSkills(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	d := fakebin.New(t)
	m.path = append(m.path, d.Path())
	d.SkillCLI("mycli", map[string]string{"notes": "# Notes\n"})
	ask := &pickAsker{}
	ch, err := m.open(Options{Asker: ask}).Add(t.Context(), "mycli", AddOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if ask.q.Kind != AskAddSkills || ask.q.Subject != "mycli" || !ask.q.Default || !slices.Equal(ask.q.Detail, []string{"notes"}) {
		t.Fatalf("question = %+v", ask.q)
	}
	text := readFile(t, filepath.Join(m.home, "toolbed.yaml"))
	want := "version: 1\ntools:\n  mycli:\n    skills: {command: [mycli, skills, --setup, '{dir}']}\n"
	if text != want {
		t.Fatalf("config =\n%s\nwant\n%s", text, want)
	}
	if len(ch.Skills) != 1 || ch.Skills[0].Skill != "notes" || ch.Skills[0].Action != SkillNew {
		t.Fatalf("skills = %+v", ch.Skills)
	}
	if _, err := os.Stat(filepath.Join(m.home, "skills", "notes", "SKILL.md")); err != nil {
		t.Fatalf("the skill was not stored: %v", err)
	}
}

func TestAddProbeNo(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	d := fakebin.New(t)
	m.path = append(m.path, d.Path())
	d.SkillCLI("mycli", map[string]string{"notes": "# Notes\n"})
	ask := &noAsker{}
	if _, err := m.open(Options{Asker: ask}).Add(t.Context(), "mycli", AddOptions{}); err != nil {
		t.Fatal(err)
	}
	if ask.q.Kind != AskAddSkills {
		t.Fatalf("question = %+v", ask.q)
	}
	if strings.Contains(readFile(t, filepath.Join(m.home, "toolbed.yaml")), "skills:") {
		t.Fatal("a no answer wrote the skills part")
	}
}

func TestAddProbeNoStandard(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	d := fakebin.New(t)
	m.path = append(m.path, d.Path())
	d.Program("nostdcli", "exit 2\n")
	ask := &pickAsker{}
	if _, err := m.open(Options{Asker: ask}).Add(t.Context(), "nostdcli", AddOptions{}); err != nil {
		t.Fatal(err)
	}
	if ask.q.Kind != "" {
		t.Fatalf("asked a question for a CLI with no standard: %+v", ask.q)
	}
	if strings.Contains(readFile(t, filepath.Join(m.home, "toolbed.yaml")), "skills:") {
		t.Fatal("a CLI with no standard got a skills part")
	}
}

func TestAddNoTerminal(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	d := fakebin.New(t)
	m.path = append(m.path, d.Path())
	d.SkillCLI("mycli", map[string]string{"notes": "# Notes\n"})
	ch, err := m.open(Options{}).Add(t.Context(), "mycli", AddOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want := "add the skills with: toolbed add mycli --skills setup"
	if !slices.Contains(ch.Notes, want) {
		t.Fatalf("notes = %q, want %q", ch.Notes, want)
	}
	if strings.Contains(readFile(t, filepath.Join(m.home, "toolbed.yaml")), "skills:") {
		t.Fatal("no terminal wrote the skills part")
	}
}

func TestAddSkillsOwn(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	ch, err := m.open(Options{}).Add(t.Context(), "report-style", AddOptions{
		Skills: &SkillSpec{From: SkillSource(SkillOwn)}, NoInstall: true})
	if err != nil {
		t.Fatal(err)
	}
	text := readFile(t, filepath.Join(m.home, "toolbed.yaml"))
	if !strings.Contains(text, "    skills: own\n") {
		t.Fatalf("config =\n%s", text)
	}
	if _, err := os.Stat(filepath.Join(m.home, "skills", "report-style")); !os.IsNotExist(err) {
		t.Fatalf("Add made the store folder for an own copy: %v", err)
	}
	if ch.Skills != nil {
		t.Fatalf("NoInstall ran the skill sync: %+v", ch.Skills)
	}
}

func TestAddNeverExport(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	d := fakebin.New(t)
	m.path = append(m.path, d.Path())
	d.SkillCLI("mycli", map[string]string{"notes": "# Notes\n"})
	if _, err := m.open(Options{Asker: yesAsker{}}).Add(t.Context(), "mycli", AddOptions{}); err != nil {
		t.Fatal(err)
	}
	text := readFile(t, filepath.Join(m.home, "toolbed.yaml"))
	if strings.Contains(text, "--export") || !strings.Contains(text, "--setup") {
		t.Fatalf("config =\n%s", text)
	}
}

func TestListLoginColumn(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	m.bin.Program("sling", `echo ran >"$FAKE_DIR/ran"; echo ok; exit 0`)
	m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ntools:\n  sling:\n    check: [sling, conns, list]\n")
	m.write(filepath.Join(m.home, "cache", "logins.json"),
		`{"sling":{"state":"ok","detail":"6 connections","checked_at":"2026-12-18T00:00:00Z"}}`)
	rows, err := m.open(Options{}).List(t.Context(), ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Login == nil {
		t.Fatalf("rows = %+v", rows)
	}
	if l := rows[0].Login; l.State != LoginOK || l.Detail != "6 connections" || l.Kind != LoginCommand || l.Tool != "sling" {
		t.Fatalf("login = %+v", l)
	}
	if _, err := os.Stat(filepath.Join(m.bin.Path(), "ran")); err == nil {
		t.Fatal("List ran the check command")
	}
}

func TestAddFindsMCP(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	m.bin.Program("mycli", `case "$1 $2" in
"skills --json") echo '{"bin":"mycli","commands":{"name":"mycli","commands":[{"path":"mcp","name":"mcp"}]}}'; exit 0;;
"skills --setup") exit 2;;
*) exit 2;;
esac
`)
	ch, err := m.open(Options{Asker: yesAsker{}}).Add(t.Context(), "mycli", AddOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !ch.Changed {
		t.Fatalf("change = %+v", ch)
	}
	text := readFile(t, filepath.Join(m.home, "toolbed.yaml"))
	if !strings.Contains(text, "mcp: {command: [mycli, mcp]}") {
		t.Fatalf("config =\n%s", text)
	}
	if strings.Contains(text, "login:") || strings.Contains(text, "check:") {
		t.Fatalf("config has a login part:\n%s", text)
	}
}

func TestAddFindsLogin(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	m.bin.Program("mycli", `case "$1 $2" in
"skills --json") echo '{"bin":"mycli","commands":{"name":"mycli","commands":[{"name":"auth","commands":[{"name":"login"},{"name":"status"}]}]}}'; exit 0;;
"skills --setup") exit 2;;
"auth status") exit 1;;
"auth login") exit 0;;
*) exit 2;;
esac
`)
	if _, err := m.open(Options{Asker: yesAsker{}}).Add(t.Context(), "mycli", AddOptions{}); err != nil {
		t.Fatal(err)
	}
	text := readFile(t, filepath.Join(m.home, "toolbed.yaml"))
	if !strings.Contains(text, "login: [mycli, auth, login]") || !strings.Contains(text, "check: [mycli, auth, status]") {
		t.Fatalf("config =\n%s", text)
	}
}

func TestAddNoTerminalNoParts(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	m.bin.Program("mycli", `case "$1 $2" in
"skills --json") echo '{"bin":"mycli","commands":{"name":"mycli","commands":[{"name":"mcp"},{"name":"auth","commands":[{"name":"login"},{"name":"status"}]}]}}'; exit 0;;
"skills --setup") exit 2;;
*) exit 2;;
esac
`)
	ch, err := m.open(Options{}).Add(t.Context(), "mycli", AddOptions{})
	if err != nil {
		t.Fatal(err)
	}
	text := readFile(t, filepath.Join(m.home, "toolbed.yaml"))
	if strings.Contains(text, "mcp:") || strings.Contains(text, "login:") || strings.Contains(text, "check:") {
		t.Fatalf("no terminal wrote a part:\n%s", text)
	}
	joined := strings.Join(ch.Notes, "\n")
	if !strings.Contains(joined, "mcp") || !strings.Contains(joined, "login") {
		t.Fatalf("notes = %q", ch.Notes)
	}
}

func newFakeMachine(t *testing.T) *fakeMachine {
	t.Helper()
	root := t.TempDir()
	m := &fakeMachine{t: t, root: root, bin: fakebin.New(t), prefix: filepath.Join(root, "brew"),
		home: filepath.Join(root, "toolbed"), user: filepath.Join(root, "user")}
	m.bin.File("brew.json", fakeBrewJSON)
	m.bin.Program("brew", `case "$1" in
--prefix) echo '`+m.prefix+`';;
info) /bin/cat "$FAKE_DIR/.out/brew.json";;
uninstall) echo "$*" >"$FAKE_DIR/.out/uninstalled"; exit 1;;
*) exit 1;;
esac`)
	for _, c := range []string{"jq/1.7.1/bin/jq", "imagemagick/7.1.1-41/bin/magick", "imagemagick/7.1.1-41/bin/convert", "rg/14.1.0/bin/rg"} {
		m.exe(filepath.Join(m.prefix, "Cellar", c))
		rel := filepath.Join("..", "Cellar", c)
		m.symlink(rel, filepath.Join(m.prefix, "bin", filepath.Base(c)))
	}
	m.path = []string{m.bin.Path(), filepath.Join(m.prefix, "bin")}
	return m
}
