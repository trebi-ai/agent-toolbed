package toolbed

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
)

// Level is how bad a finding is.
type Level string

// Finding is one result of a check. Fix is the command that fixes it, for
// the output. A finding that Doctor can fix with Fix set in DoctorOptions
// has Fixable true.
type Finding struct {
	Area    string `json:"area"`
	Subject string `json:"subject,omitempty"`
	Text    string `json:"text"`
	Fix     string `json:"fix,omitempty"`
	Level   Level  `json:"level"`
	Fixable bool   `json:"fixable,omitempty"`
	fix     func(context.Context) error
}

// Check is one area of Doctor. A product adds its own checks, for example
// of the hooks of a shell, in DoctorOptions.Extra.
type Check struct {
	Area string
	Run  func(ctx context.Context) ([]Finding, error)
}

// DoctorOptions configures Doctor. Fix runs the fix of each finding that
// has one. DryRun lists the fixes and runs none. Dir is the folder of the
// folder pins; empty is the work folder. Extra runs after the built-in
// checks.
type DoctorOptions struct {
	Fix    bool
	DryRun bool
	Dir    string
	Extra  []Check
}

// Report is the result of Doctor. Findings are what is left. Fixed are the
// findings that a fix removed.
type Report struct {
	Findings []Finding `json:"findings"`
	Fixed    []Finding `json:"fixed,omitempty"`
}

const (
	LevelOK      Level = "ok"
	LevelNote    Level = "note"
	LevelProblem Level = "problem"
)

// modulePath is the path of this module in the build info.
const modulePath = "github.com/trebi-ai/agent-toolbed"

// WithFix gives the finding with a fix that Doctor runs with Fix set.
func (f Finding) WithFix(fix func(context.Context) error) Finding {
	f.fix, f.Fixable = fix, fix != nil
	return f
}

// same is true for a finding about the same thing with the same text.
func (f Finding) same(o Finding) bool {
	return f.Area == o.Area && f.Subject == o.Subject && f.Text == o.Text
}

// Problems gives the count of the problems.
func (r Report) Problems() int { return r.count(LevelProblem) }

// Notes gives the count of the notes.
func (r Report) Notes() int { return r.count(LevelNote) }

func (r Report) count(l Level) int {
	n := 0
	for _, f := range r.Findings {
		if f.Level == l {
			n++
		}
	}
	return n
}

// Doctor checks the managers, the links in <home>/bin, the versions, the
// lock, the collisions, the state folders and the binary, then the Extra
// checks. With Fix, it runs each fix once and checks again. A version
// mismatch and a note have no fix: the user chooses.
func (b *Bed) Doctor(ctx context.Context, o DoctorOptions) (Report, error) {
	dir := cmp.Or(o.Dir, b.workDir)
	dry := o.DryRun || b.dryRun
	checks := append([]Check{
		{"managers", b.checkManagers},
		{"links", b.checkLinks},
		{"versions", func(ctx context.Context) ([]Finding, error) { return b.checkVersions(ctx, dry) }},
		{"lock", b.checkLock},
		{"skills", b.checkSkills},
		{"Includes", b.checkIncludes},
		{"collisions", func(ctx context.Context) ([]Finding, error) { return b.checkCollisions(ctx, dir) }},
		{"state", b.checkState},
		{"binary", b.checkBinary},
		{"views", b.checkViews},
		{"hooks", b.checkHooks},
	}, append(b.platformChecks(), o.Extra...)...)
	first := runChecks(ctx, checks)
	if !o.Fix || dry {
		return Report{Findings: first}, ctx.Err()
	}
	if err := b.writable(); err != nil {
		return Report{Findings: first}, err
	}
	var failed []Finding
	ran := map[string]bool{}
	for _, f := range first {
		key := cmp.Or(f.Fix, f.Area+" "+f.Subject)
		if f.fix == nil || ran[key] {
			continue
		}
		ran[key] = true
		if err := f.fix(ctx); err != nil {
			failed = append(failed, Finding{Area: f.Area, Subject: f.Subject, Level: LevelProblem, Text: "the fix failed: " + err.Error()})
		}
	}
	rep := Report{Findings: append(runChecks(ctx, checks), failed...)}
	for _, f := range first {
		if f.fix != nil && !slices.ContainsFunc(rep.Findings, f.same) {
			rep.Fixed = append(rep.Fixed, f)
		}
	}
	return rep, ctx.Err()
}

// checkHooks checks the shell files, the user PATH of Windows, and the
// hooks of each harness.
func (b *Bed) checkHooks(ctx context.Context) ([]Finding, error) {
	hfs, err := b.Hooks().DoctorFindings(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Finding, 0, len(hfs))
	for _, hf := range hfs {
		f := Finding{Area: hf.Area, Subject: hf.Subject, Text: hf.Text, Fix: hf.Fix, Level: LevelNote}
		if hf.Problem {
			f.Level = LevelProblem
		}
		if hf.Fixable() {
			f = f.WithFix(hf.Run)
		}
		out = append(out, f)
	}
	return out, nil
}

func (b *Bed) checkManagers(ctx context.Context) ([]Finding, error) {
	var out []Finding
	if b.badManagers != nil {
		errs := []error{b.badManagers}
		if j, ok := b.badManagers.(interface{ Unwrap() []error }); ok {
			errs = j.Unwrap()
		}
		for _, err := range errs {
			out = append(out, Finding{Subject: "manager file", Level: LevelProblem, Text: err.Error() + "; the file is left out",
				Fix: "edit or remove the file in " + b.tilde(b.home.Managers())})
		}
	}
	ms, err := b.managers(ctx)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(ms))
	for _, m := range ms {
		names = append(names, m.Name())
	}
	return append(out, Finding{Level: LevelOK, Text: fmt.Sprintf("%d found: %s", len(ms), strings.Join(names, ", "))}), nil
}

func (b *Bed) checkLinks(ctx context.Context) ([]Finding, error) {
	rep, want, err := b.reconcile(ctx, true)
	if err != nil {
		return nil, err
	}
	entries, err := NewBin(b.home.Bin(), b.self).Entries()
	if err != nil {
		return nil, err
	}
	have := map[string]BinEntry{}
	for _, e := range entries {
		have[e.Command] = e
	}
	fix := func(ctx context.Context) error { _, err := b.Reconcile(ctx); return err }
	problem := func(c, text string) Finding {
		return Finding{Subject: c, Level: LevelProblem, Text: text, Fix: b.name + " doctor --fix"}.WithFix(fix)
	}
	var out []Finding
	for _, c := range rep.Linked {
		switch e, ok := have[c]; {
		case !ok:
			out = append(out, problem(c, "no link"))
		case e.Target != "" && !fileExists(e.Target):
			out = append(out, problem(c, "the link points to a missing file: "+b.tilde(e.Target)))
		default:
			out = append(out, problem(c, "the link points to "+b.tilde(cmp.Or(e.Target, "a stub"))+"; the copy is "+b.tilde(want[c].Target)))
		}
	}
	for _, c := range rep.Stubbed {
		out = append(out, problem(c, "no link and no stub"))
	}
	for _, c := range rep.Removed {
		out = append(out, problem(c, "no declared tool gives it"))
	}
	out = append(out, b.foreignFindings(entries, want)...)
	good := len(want) - len(rep.Linked) - len(rep.Stubbed)
	return append(out, Finding{Level: LevelOK, Text: fmt.Sprintf("%d of %d commands have a link or a stub", good, len(want))}), nil
}

// foreignFindings gives a note for each file in <home>/bin that the tool
// did not write. Reconcile never touches it.
func (b *Bed) foreignFindings(entries []BinEntry, want map[string]BinEntry) []Finding {
	var out []Finding
	for _, e := range entries {
		if _, ok := want[e.Command]; ok || e.Command == SelfCommand || b.ours(e) {
			continue
		}
		text := b.name + " did not write it; it stays"
		if e.Target != "" && !fileExists(e.Target) {
			text = "the link points to a missing file: " + b.tilde(e.Target) + "; " + text
		}
		out = append(out, Finding{Subject: e.Command, Level: LevelNote, Text: text, Fix: "remove " + b.tilde(NewBin(b.home.Bin(), b.self).file(e.Command))})
	}
	return out
}

// checkVersions writes the stamps of the copies, except with dry.
func (b *Bed) checkVersions(ctx context.Context, dry bool) ([]Finding, error) {
	st, err := loadMachine(b.home.Machine())
	if err != nil {
		return nil, err
	}
	mms, err := b.mismatches(ctx, st)
	if err != nil {
		return nil, err
	}
	if !dry {
		if err := st.save(); err != nil {
			return nil, err
		}
	}
	var out []Finding
	for _, m := range mms {
		f := Finding{Subject: m.Tool, Level: LevelProblem, Fix: b.name + " pin " + m.Tool,
			Text: fmt.Sprintf("%s here, lock %s", m.Local, m.Locked)}
		if m.Kept {
			f.Level, f.Text = LevelNote, fmt.Sprintf("two copies: %s here, %s for strict runs", m.Local, m.Locked)
		}
		out = append(out, f)
	}
	if len(out) == 0 {
		out = append(out, Finding{Level: LevelOK, Text: "each copy agrees with the lock"})
	}
	return out, nil
}

func (b *Bed) checkLock(_ context.Context) ([]Finding, error) {
	var out []Finding
	n := 0
	for _, d := range b.Set().Tools() {
		e, ok := b.lock.Entry(d.Name)
		lockFix := func(platforms ...Platform) func(context.Context) error {
			return func(ctx context.Context) error {
				_, err := b.LockTools(ctx, LockOptions{Tools: []string{d.Name}, Platforms: platforms})
				return err
			}
		}
		f := Finding{Subject: d.Name, Level: LevelProblem, Fix: b.name + " lock " + d.Name}
		switch {
		case !ok || e.Version == "":
			f.Text = "no lock entry"
			out = append(out, f.WithFix(lockFix()))
		case e.Source == "":
			f.Level, f.Text, f.Fix = LevelNote, "no source for other machines", fmt.Sprintf("%s add %s --from <source>", b.name, d.Name)
			out = append(out, f)
		case e.Source.binary() && !e.hasAsset(b.platform):
			f.Text, f.Fix = "no download for "+string(b.platform), f.Fix+" --platform "+string(b.platform)
			out = append(out, f.WithFix(lockFix(append(slices.Sorted(maps.Keys(e.Assets)), b.platform)...)))
		case e.Source.System() && len(e.System) == 0:
			f.Text = "no system package name"
			out = append(out, f.WithFix(lockFix()))
		default:
			n++
		}
	}
	return append(out, Finding{Level: LevelOK, Text: fmt.Sprintf("%d tools locked for %s", n, b.platform)}), nil
}

// checkIncludes reports missing include files, cycles and absolute paths.
func (b *Bed) checkIncludes(_ context.Context) ([]Finding, error) {
	if len(b.badIncludes) == 0 {
		return []Finding{{Level: LevelOK, Text: "none"}}, nil
	}
	return slices.Clone(b.badIncludes), nil
}

func (b *Bed) checkCollisions(ctx context.Context, dir string) ([]Finding, error) {
	cs, err := b.Collisions(ctx, dir)
	if err != nil {
		return nil, err
	}
	out := make([]Finding, 0, len(cs))
	for _, c := range cs {
		out = append(out, Finding{Subject: cmp.Or(c.Tool, c.Command), Level: LevelNote, Text: c.Note})
	}
	if len(out) == 0 {
		out = append(out, Finding{Level: LevelOK, Text: "none"})
	}
	return out, nil
}

func (b *Bed) checkState(_ context.Context) ([]Finding, error) {
	var out []Finding
	for _, d := range b.Set().Tools() {
		s := d.Spec.State
		if s == nil {
			continue
		}
		p := s.Path
		if rest, ok := strings.CutPrefix(p, "~"); ok && b.env.Home != "" {
			p = filepath.Join(b.env.Home, rest)
		}
		f := Finding{Subject: s.Path, Level: LevelOK, Text: "present"}
		if _, err := os.Stat(p); err != nil {
			f.Level, f.Text = LevelNote, "not on this machine; "+d.Name+" may not have run here"
		}
		out = append(out, f)
	}
	if len(out) == 0 {
		out = append(out, Finding{Level: LevelOK, Text: "no state folders declared"})
	}
	return out, nil
}

func (b *Bed) checkBinary(_ context.Context) ([]Finding, error) {
	this := cmp.Or(b.build, "devel")
	by := b.lock.WrittenBy
	f := Finding{Level: LevelOK, Text: writtenByName + " " + this}
	if by == "" {
		return []Finding{f}, nil
	}
	f.Text += "; the lock was written by " + by
	_, other, _ := strings.Cut(by, " ")
	ov, tv := ParseVersion(other), ParseVersion(b.build)
	if len(ov.Parts) > 0 && len(tv.Parts) > 0 && ov.Parts[0] != tv.Parts[0] {
		f.Level = LevelNote
		f.Text = fmt.Sprintf("the lock was written by %s, and this is %s %s: two major versions read this home", by, writtenByName, this)
		f.Fix = "use one major version of " + writtenByName + " on this machine"
	}
	return []Finding{f}, nil
}

// runChecks runs each check. A check that fails gives a problem in its
// area.
func runChecks(ctx context.Context, checks []Check) []Finding {
	out := []Finding{}
	for _, c := range checks {
		fs, err := c.Run(ctx)
		if err != nil {
			if errors.Is(err, ctx.Err()) && ctx.Err() != nil {
				return out
			}
			fs = []Finding{{Level: LevelProblem, Text: "the check failed: " + err.Error()}}
		}
		for _, f := range fs {
			f.Area = cmp.Or(f.Area, c.Area)
			out = append(out, f)
		}
	}
	return out
}

// moduleVersion gives the version of this module in the build, with no
// leading v, or empty for a build from a work tree.
func moduleVersion() string {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	v := ""
	if bi.Main.Path == modulePath {
		v = bi.Main.Version
	}
	for _, d := range bi.Deps {
		if d.Path == modulePath {
			v = d.Version
		}
	}
	if v == "(devel)" {
		return ""
	}
	return strings.TrimPrefix(v, "v")
}
