package toolbed

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/trebi-ai/agent-toolbed/harness"
)

const (
	sum1 = "1111111111111111111111111111111111111111111111111111111111111111"
	sum2 = "2222222222222222222222222222222222222222222222222222222222222222"
)

// fakeLock is a toolbed.lock with one tool of each kind.
const fakeLock = `version: 1
tools:
  jq:
    version: 1.7.1
    source: aqua:jqlang/jq
    bins: [jq]
    assets:
      darwin-arm64: {url: "https://example.com/jq-macos-arm64", sha256: ` + sum1 + `}
  sling:
    version: 1.6.8
    source: github:slingdata-io/sling-cli
    bins: [sling]
    assets:
      darwin-arm64: {url: "https://example.com/sling_darwin_arm64.tar.gz", sha256: ` + sum2 + `}
      linux-amd64: {url: "https://example.com/sling_linux_amd64.tar.gz", sha256: ` + sum2 + `}
  yq:
    version: 4.44.3
    source: aqua:mikefarah/yq
    assets:
      darwin-arm64: {url: "https://example.com/yq_darwin_arm64", sha256: ` + sum1 + `}
  ffmpeg:
    version: "6.1"
    source: system
    system: {brew: ffmpeg}
  gimp:
    version: "2.10"
    source: system
    system: {apt: gimp}
`

// fakeMiseLock is the mise.lock that the fake mise writes for sling.
const fakeMiseLock = `lockfile_version = 5

[[tools."github:slingdata-io/sling-cli"]]
version = "1.6.8"
backend = "github:slingdata-io/sling-cli"

[tools."github:slingdata-io/sling-cli"."platforms.macos-arm64"]
checksum = "sha256:` + sum2 + `"
url = "https://example.com/sling_darwin_arm64.tar.gz"

[tools."github:slingdata-io/sling-cli"."platforms.linux-x64"]
checksum = "sha256:` + sum2 + `"
url = "https://example.com/sling_linux_amd64.tar.gz"
`

func TestPlan(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		tool     string
		platform Platform
		want     Step
	}{
		{"copy at the locked version", "jq", DarwinARM64,
			Step{Tool: "jq", Action: ActionUseCopy, Version: "1.7.1", Source: "aqua:jqlang/jq", Manager: "brew"}},
		{"exact source with an asset", "sling", DarwinARM64,
			Step{Tool: "sling", Action: ActionInstall, Version: "1.6.8", Source: "github:slingdata-io/sling-cli", Manager: "mise"}},
		{"brew gives a close version", "ffmpeg", DarwinARM64,
			Step{Tool: "ffmpeg", Action: ActionSystem, Version: "6.1", Source: "system", Manager: "brew",
				Argv: []string{"brew", "install", "ffmpeg"}, Close: true, Note: "Homebrew gives 7.1; the lock has 6.1"}},
		{"only apt", "gimp", LinuxAMD64,
			Step{Tool: "gimp", Action: ActionNeedsRoot, Version: "2.10", Source: "system", Manager: "apt",
				Argv: []string{"sudo", "apt-get", "install", "-y", "gimp"}}},
		{"no asset for this platform", "yq", LinuxARM64,
			Step{Tool: "yq", Action: ActionNoSource, Version: "4.44.3", Source: "aqua:mikefarah/yq",
				Note: "no source for linux-arm64: run `toolbed add yq --from <source>`"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			m := newPlanMachine(t)
			plan, err := m.open(Options{Platform: tt.platform}).Plan(t.Context(), SyncOptions{Tools: []string{tt.tool}})
			if err != nil {
				t.Fatal(err)
			}
			if len(plan.Steps) != 1 {
				t.Fatalf("steps = %+v", plan.Steps)
			}
			got := plan.Steps[0]
			got.Copy = ""
			if !equalStep(got, tt.want) {
				t.Fatalf("step =\n%+v\nwant\n%+v", got, tt.want)
			}
		})
	}
	t.Run("locked and not in the lock", func(t *testing.T) {
		t.Parallel()
		m := newPlanMachine(t)
		m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ntools:\n  rg:\n")
		_, err := m.open(Options{}).Plan(t.Context(), SyncOptions{Locked: true})
		if !errors.Is(err, ErrNotLocked) {
			t.Fatalf("err = %v, want ErrNotLocked", err)
		}
	})
}

func TestSyncNeedsOnly(t *testing.T) {
	t.Parallel()
	m := newPlanMachine(t)
	needs := m.write(filepath.Join(m.root, "ws", "needs.yaml"), "needs: [sling]\n")
	plan, err := m.open(Options{}).Plan(t.Context(), SyncOptions{Needs: needs})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Steps) != 1 || plan.Steps[0].Tool != "sling" {
		t.Fatalf("steps = %+v", plan.Steps)
	}
	rep, err := m.open(Options{}).Sync(t.Context(), SyncOptions{Needs: needs})
	if err != nil {
		t.Fatal(err)
	}
	if got := m.out("installs"); got != "github:slingdata-io/sling-cli@1.6.8\n" {
		t.Fatalf("installs = %q", got)
	}
	if len(rep.Results) != 1 || rep.Results[0].Err != nil || !strings.HasSuffix(rep.Results[0].Path, "/1.6.8/bin/sling") {
		t.Fatalf("results = %+v", rep.Results)
	}
	if target, err := os.Readlink(filepath.Join(m.home, "bin", "sling")); err != nil || target != rep.Results[0].Path {
		t.Fatalf("link = %q, %v", target, err)
	}
	if !strings.Contains(m.out("mise.argv"), "install --locked github:slingdata-io/sling-cli@1.6.8") {
		t.Fatalf("mise calls = %q", m.out("mise.argv"))
	}
}

func TestSyncNeverSudo(t *testing.T) {
	t.Parallel()
	m := newPlanMachine(t)
	m.bin.Program("sudo", `echo "$*" >"$FAKE_DIR/.out/sudo"; exit 1`)
	m.bin.Program("apt-get", `echo "$*" >"$FAKE_DIR/.out/apt-get"; exit 1`)
	rep, err := m.open(Options{Platform: LinuxAMD64}).Sync(t.Context(), SyncOptions{Tools: []string{"gimp"}, Locked: true})
	if err != nil {
		t.Fatal(err)
	}
	if m.out("sudo") != "" || m.out("apt-get") != "" {
		t.Fatalf("sync ran sudo %q or apt-get %q", m.out("sudo"), m.out("apt-get"))
	}
	if len(rep.Results) != 1 || rep.Results[0].Step.Action != ActionNeedsRoot {
		t.Fatalf("results = %+v", rep.Results)
	}
}

func TestSyncDryRun(t *testing.T) {
	t.Parallel()
	m := newPlanMachine(t)
	rep, err := m.open(Options{}).Sync(t.Context(), SyncOptions{DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Results) != 5 || m.out("mise.argv") != "" {
		t.Fatalf("results %+v, mise calls %q", rep.Results, m.out("mise.argv"))
	}
	if _, err := os.Stat(filepath.Join(m.home, "bin")); err == nil {
		t.Fatal("a dry run wrote bin")
	}
}

// repoMiseLock is the mise.lock that the fake mise writes for a github
// source of jq.
const repoMiseLock = `lockfile_version = 5

[[tools."github:jqlang/jq"]]
version = "1.7.1"
backend = "github:jqlang/jq"

[tools."github:jqlang/jq"."platforms.macos-arm64"]
checksum = "sha256:` + sum1 + `"
url = "https://example.com/jq-macos-arm64"
`

// TestPlanAsksForSources pins that the step that plans the tools asks the
// question of the repository one time when its file names a tool source
// that the person did not trust. A yes records the skills and the tool
// sources, and the plan uses the source. A no gives the note and the
// no_source case.
func TestPlanAsksForSources(t *testing.T) {
	t.Parallel()
	const source = "github:jqlang/jq@1.7.1"
	// sourceMachine has a repository that names a source for jq and a
	// skill, a fake mise, and no copy of jq.
	sourceMachine := func(t *testing.T) (*fakeMachine, string) {
		t.Helper()
		m := newSourceMachine(t)
		m.fakeMise(repoMiseLock)
		m.path = m.path[:1] // no copy of jq on this machine
		r := m.repo()
		m.write(filepath.Join(r, RepoFileName), `needs: [jq]
tools:
  jq:
    from: "`+source+`"
  notes:
    skills: {from: "local:./skills/notes"}
`)
		m.write(filepath.Join(r, "skills", "notes", "SKILL.md"), "# Notes\n")
		installHarnesses(t, m, harness.Claude)
		return m, r
	}
	noSource := Step{Tool: "jq", Action: ActionNoSource,
		Note: "no source: this repository names one that is not trusted. Run: toolbed trust"}
	t.Run("yes", func(t *testing.T) {
		t.Parallel()
		m, r := sourceMachine(t)
		ask := &countAsker{yes: true}
		b := m.open(Options{WorkDir: r, Asker: ask})
		rep, err := b.Sync(t.Context(), SyncOptions{})
		if err != nil {
			t.Fatal(err)
		}
		want := Question{Kind: AskTrustRepo, Subject: r,
			Text:   "Trust the 1 tool sources and 1 skills that " + b.tilde(r) + " asks for?",
			Detail: []string{"tool jq  " + source, "notes  local:./skills/notes"}}
		if ask.n != 1 || !reflect.DeepEqual(ask.q, want) {
			t.Fatalf("%d questions, last %+v, want %+v", ask.n, ask.q, want)
		}
		install := Step{Tool: "jq", Action: ActionInstall, Version: "1.7.1", Source: source, Manager: "mise"}
		if len(rep.Results) != 1 || rep.Results[0].Err != nil || !equalStep(rep.Results[0].Step, install) {
			t.Fatalf("results = %+v, want %+v", rep.Results, install)
		}
		if got := m.out("installs"); got != "github:jqlang/jq@1.7.1\n" {
			t.Fatalf("mise installs = %q", got)
		}
		tr, err := LoadTrust(filepath.Join(m.home, "trust.json"))
		if err != nil {
			t.Fatal(err)
		}
		if !tr.AllowsTool(r, "jq", source) || !tr.Allows(r, "notes", "local:./skills/notes") {
			t.Fatal("the yes did not record the skill and the tool source")
		}
		if _, err := os.Lstat(filepath.Join(r, ".claude", "skills", "notes")); err != nil {
			t.Fatalf("the skill link: %v", err)
		}
	})
	t.Run("no", func(t *testing.T) {
		t.Parallel()
		m, r := sourceMachine(t)
		ask := &countAsker{}
		rep, err := m.open(Options{WorkDir: r, Asker: ask}).Sync(t.Context(), SyncOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if ask.n != 1 || ask.q.Kind != AskTrustRepo {
			t.Fatalf("%d questions, last %+v; the skill step asked again", ask.n, ask.q)
		}
		if len(rep.Results) != 1 || !equalStep(rep.Results[0].Step, noSource) {
			t.Fatalf("results = %+v, want %+v", rep.Results, noSource)
		}
		if !slices.Contains(rep.Warnings, "this repository asks for 1 tool sources. Run: toolbed trust") {
			t.Fatalf("warnings = %q", rep.Warnings)
		}
		found := false
		for _, n := range rep.SkillNotes {
			found = found || n.Text == "this repository asks for 1 skills. Run: toolbed trust"
		}
		if !found {
			t.Fatalf("skill notes = %+v", rep.SkillNotes)
		}
		if _, err := os.Stat(filepath.Join(m.home, "trust.json")); !os.IsNotExist(err) {
			t.Fatalf("a no wrote the trust record: %v", err)
		}
		if _, err := os.Lstat(filepath.Join(r, ".claude", "skills", "notes")); !os.IsNotExist(err) {
			t.Fatalf("a no made a skill link: %v", err)
		}
	})
	t.Run("no terminal", func(t *testing.T) {
		t.Parallel()
		m, r := sourceMachine(t)
		rep, err := m.open(Options{WorkDir: r}).Sync(t.Context(), SyncOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if len(rep.Results) != 1 || !equalStep(rep.Results[0].Step, noSource) || len(rep.Warnings) != 1 {
			t.Fatalf("results = %+v, warnings %q", rep.Results, rep.Warnings)
		}
	})
	t.Run("plan and lock ask too", func(t *testing.T) {
		t.Parallel()
		m, r := sourceMachine(t)
		ask := &countAsker{yes: true}
		b := m.open(Options{WorkDir: r, Asker: ask})
		plan, err := b.Plan(t.Context(), SyncOptions{})
		if err != nil {
			t.Fatal(err)
		}
		withSource := Step{Tool: "jq", Action: ActionNoSource, Source: source,
			Note: "no version in the lock: run `toolbed lock jq` on a machine that has it"}
		if ask.n != 1 || len(plan.Steps) != 1 || !equalStep(plan.Steps[0], withSource) {
			t.Fatalf("%d questions, plan %+v", ask.n, plan)
		}
		lr, err := b.LockTools(t.Context(), LockOptions{Tools: []string{"jq"}})
		if err != nil {
			t.Fatal(err)
		}
		if ask.n != 1 || len(lr.Changes) != 1 || lr.Changes[0].Source != source {
			t.Fatalf("%d questions, lock %+v; the plan recorded the trust", ask.n, lr)
		}
	})
	t.Run("lock asks alone", func(t *testing.T) {
		t.Parallel()
		m, r := sourceMachine(t)
		ask := &countAsker{yes: true}
		lr, err := m.open(Options{WorkDir: r, Asker: ask}).LockTools(t.Context(), LockOptions{Tools: []string{"jq"}})
		if err != nil {
			t.Fatal(err)
		}
		install := Step{Tool: "jq", Action: ActionInstall, Version: "1.7.1", Source: source, Manager: "mise"}
		plan, err := m.open(Options{WorkDir: r}).Plan(t.Context(), SyncOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if ask.n != 1 || len(lr.Changes) != 1 || lr.Changes[0].Source != source || len(plan.Steps) != 1 ||
			!equalStep(plan.Steps[0], install) {
			t.Fatalf("%d questions, lock %+v, plan %+v", ask.n, lr, plan)
		}
	})
	t.Run("a dry run asks nothing", func(t *testing.T) {
		t.Parallel()
		m, r := sourceMachine(t)
		ask := &countAsker{yes: true}
		b := m.open(Options{WorkDir: r, Asker: ask})
		plan, err := b.Plan(t.Context(), SyncOptions{DryRun: true})
		if err != nil {
			t.Fatal(err)
		}
		if ask.n != 0 || len(plan.Steps) != 1 || !equalStep(plan.Steps[0], noSource) {
			t.Fatalf("%d questions, plan %+v", ask.n, plan)
		}
		rep, err := b.Sync(t.Context(), SyncOptions{DryRun: true})
		if err != nil {
			t.Fatal(err)
		}
		if ask.n != 0 || len(rep.Results) != 1 || !equalStep(rep.Results[0].Step, noSource) || len(rep.Warnings) != 1 {
			t.Fatalf("%d questions, results %+v, warnings %q", ask.n, rep.Results, rep.Warnings)
		}
		if _, err := os.Stat(filepath.Join(m.home, "trust.json")); !os.IsNotExist(err) {
			t.Fatalf("a dry run wrote the trust record: %v", err)
		}
	})
}

// newPlanMachine has the tools of fakeLock in the config, a fake mise, a
// fake apt and a Homebrew that offers ffmpeg 7.1.
func newPlanMachine(t *testing.T) *fakeMachine {
	t.Helper()
	m := newFakeMachine(t)
	m.fakeMise(fakeMiseLock)
	m.miseBin.File("cmd.github-slingdata-io-sling-cli", "sling")
	m.bin.File("brew-search.json", `{"formulae":[{"name":"ffmpeg","versions":{"stable":"7.1"}}]}`)
	m.bin.Program("brew", `case "$1 $2" in
--prefix*) echo '`+m.prefix+`';;
"info --json=v2") if [ "$3" = --installed ]; then /bin/cat "$FAKE_DIR/.out/brew.json"; else /bin/cat "$FAKE_DIR/.out/brew-search.json"; fi;;
"install ffmpeg") echo installed >"$FAKE_DIR/.out/brew-install";;
*) exit 1;;
esac`)
	m.bin.Program("dpkg", "exit 0")
	m.bin.Program("dpkg-query", "exit 0")
	m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ntools:\n  jq:\n  sling:\n  yq:\n  ffmpeg:\n  gimp:\n")
	m.write(filepath.Join(m.home, "toolbed.lock"), fakeLock)
	return m
}

func equalStep(a, b Step) bool {
	return a.Tool == b.Tool && a.Action == b.Action && a.Version == b.Version && a.Source == b.Source &&
		a.Manager == b.Manager && slices.Equal(a.Argv, b.Argv) && a.Close == b.Close && a.Note == b.Note
}
