package harness

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/trebi-ai/agent-toolbed/internal/fileedit"
)

// HookOptions configures the hooks of a machine. UserHome is the home of
// the user. Getenv reads the environment, nil is os.Getenv. GOOS empty is
// runtime.GOOS. Self is the argv of the CLI that the blocks run. Bin is the
// tools folder that goes last on PATH. Backups is the backups folder of the
// editor. DryRun writes nothing. Documents empty is the Documents folder of
// the system. UserPath nil is the registry on Windows and none elsewhere.
// Tested nil uses ClaudeTested and CodexTested. Now nil is time.Now.
type HookOptions struct {
	UserHome  string
	Getenv    func(string) string
	GOOS      string
	Self      []string
	Bin       string
	Backups   string
	DryRun    bool
	Documents string
	UserPath  ValueStore
	Tested    map[ID]bool
	Now       func() time.Time
}

// HookSelect picks the targets of a hook command. An empty value picks the
// default of the method: the shell of $SHELL for Add and Remove, and each
// shell and each harness with a hook for Status.
type HookSelect struct {
	Shells    []Shell
	Harnesses []ID
}

// Hooks adds, removes and checks the entries that put the tools on PATH:
// the marked block in a shell file, the entry in a harness config, and the
// user PATH of Windows.
type Hooks struct {
	opts HookOptions
	ed   *fileedit.Editor
}

// NewHooks makes the hooks of a machine.
func NewHooks(o HookOptions) *Hooks {
	if o.Getenv == nil {
		o.Getenv = os.Getenv
	}
	if o.GOOS == "" {
		o.GOOS = runtime.GOOS
	}
	if o.UserHome == "" {
		o.UserHome = cmp.Or(o.Getenv("HOME"), o.Getenv("USERPROFILE"))
	}
	if o.Documents == "" {
		o.Documents = DocumentsDir()
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	ed := fileedit.NewEditor(o.Backups, o.UserHome, o.Now)
	if o.DryRun {
		ed = ed.DryRun()
	}
	return &Hooks{opts: o, ed: ed}
}

// Harnesses gives the harnesses with a hook target, in a fixed order.
func (h *Hooks) Harnesses() []ID { return []ID{Claude, Codex} }

// HookSetup is the result of Setup: one status for each target and the
// notes for harnesses or shells that were left out.
type HookSetup struct {
	Statuses []HookStatus `json:"hooks"`
	Notes    []string     `json:"notes,omitempty"`
}

// Add adds the block or entry of each selected target. An empty selection
// is the shell of $SHELL (on Windows, the shell and the user PATH). A
// target error goes into HookStatus.Error; the method returns an error
// only for a bad selection.
func (h *Hooks) Add(ctx context.Context, sel HookSelect) ([]HookStatus, error) {
	ts, err := h.selectTargets(sel, defaultCurrent)
	if err != nil {
		return nil, err
	}
	return runTargets(ctx, ts, target.Add)
}

// Remove removes the block or entry of each selected target. The selection
// rule is the same as Add.
func (h *Hooks) Remove(ctx context.Context, sel HookSelect) ([]HookStatus, error) {
	ts, err := h.selectTargets(sel, defaultCurrent)
	if err != nil {
		return nil, err
	}
	return runTargets(ctx, ts, target.Remove)
}

// Status reports each selected target. An empty selection is each shell
// and each harness with a hook.
func (h *Hooks) Status(ctx context.Context, sel HookSelect) ([]HookStatus, error) {
	ts, err := h.selectTargets(sel, defaultAll)
	if err != nil {
		return nil, err
	}
	return runTargets(ctx, ts, target.Status)
}

// RemoveAll removes every hook target, for uninstall.
func (h *Hooks) RemoveAll(ctx context.Context) ([]HookStatus, error) {
	ts := h.allTargets(true)
	return runTargets(ctx, ts, target.Remove)
}

// Setup adds the user PATH on Windows, the selected shells or the shell of
// $SHELL, and each harness whose config folder exists and whose hook
// passed a live test. A harness in sel.Harnesses is added also when
// untested. A shell or harness that is left out gives a note.
func (h *Hooks) Setup(ctx context.Context, sel HookSelect) (HookSetup, error) {
	for _, id := range sel.Harnesses {
		if !h.hasHook(id) {
			return HookSetup{}, fmt.Errorf("harness: %s has no hook", id)
		}
	}
	var ts []target
	var notes []string
	if t := h.userPathTarget(); t != nil {
		ts = append(ts, t)
	}
	shells := sel.Shells
	if len(shells) == 0 {
		if sh, ok := h.defaultShell(); ok {
			shells = []Shell{sh}
		} else {
			notes = append(notes, fmt.Sprintf("Shell     · $SHELL names no known shell; run: %s hook add --shell bash", h.program()))
		}
	}
	for _, sh := range shells {
		if !validShell(sh) {
			return HookSetup{}, fmt.Errorf("%w: %q", ErrUnknownShell, sh)
		}
		ts = append(ts, h.shellTargets(sh)...)
	}
	asked := make(map[ID]bool, len(sel.Harnesses))
	for _, id := range sel.Harnesses {
		asked[id] = true
	}
	for _, id := range h.Harnesses() {
		t, dir, _ := h.harnessTarget(id)
		switch {
		case asked[id]:
			ts = append(ts, t)
		case len(asked) > 0, !dirExists(dir):
		case !h.tested(id):
			notes = append(notes, fmt.Sprintf("%-10s· not tested yet; run: %s exec -- %s", harnessLabel(id), h.program(), id))
		default:
			ts = append(ts, t)
		}
	}
	sts, err := runTargets(ctx, ts, target.Add)
	if err != nil {
		return HookSetup{}, err
	}
	return HookSetup{Statuses: sts, Notes: notes}, nil
}

// HookFinding is one finding of the hook checks. Problem is true when the
// finding is a problem; else it is a note. Run runs the fix when the
// finding has one.
type HookFinding struct {
	Area    string `json:"area"`
	Subject string `json:"subject,omitempty"`
	Text    string `json:"text"`
	Fix     string `json:"fix,omitempty"`
	Problem bool   `json:"problem,omitempty"`
	fix     func(context.Context) error
}

// Run runs the fix of the finding, when it has one.
func (f HookFinding) Run(ctx context.Context) error {
	if f.fix == nil {
		return nil
	}
	return f.fix(ctx)
}

// Fixable is true when Run does something.
func (f HookFinding) Fixable() bool { return f.fix != nil }

// DoctorFindings checks the shell files, the user PATH of Windows, and the
// hooks of each harness. It returns no finding for a shell that has no
// block and is not the shell of $SHELL, or for a harness that is not on
// this machine.
func (h *Hooks) DoctorFindings(ctx context.Context) ([]HookFinding, error) {
	var out []HookFinding
	mine, _ := h.defaultShell()
	for _, sh := range Shells() {
		for _, t := range h.shellTargets(sh) {
			f, err := h.shellFinding(ctx, sh, mine, t)
			if err != nil {
				return nil, err
			}
			out = append(out, f...)
		}
	}
	if t := h.userPathTarget(); t != nil {
		f, err := h.userPathFindings(ctx, t)
		if err != nil {
			return nil, err
		}
		out = append(out, f...)
	}
	for _, id := range h.Harnesses() {
		t, dir, _ := h.harnessTarget(id)
		if _, err := os.Stat(dir); err != nil {
			continue // a harness that is not on this machine has nothing to check
		}
		f, err := h.harnessFindings(ctx, id, t)
		if err != nil {
			return nil, err
		}
		out = append(out, f...)
	}
	return out, nil
}

// defaultPick is the selection rule when HookSelect is empty.
type defaultPick int

const (
	defaultCurrent defaultPick = iota
	defaultAll
)

// selectTargets turns a selection into targets. A bad shell or harness is
// an error.
func (h *Hooks) selectTargets(sel HookSelect, def defaultPick) ([]target, error) {
	empty := len(sel.Shells) == 0 && len(sel.Harnesses) == 0
	if empty {
		if def == defaultAll {
			return h.allTargets(true), nil
		}
		var ts []target
		if t := h.userPathTarget(); t != nil {
			ts = append(ts, t)
		}
		sh, ok := h.defaultShell()
		if !ok {
			return nil, ErrUnknownShell
		}
		ts = append(ts, h.shellTargets(sh)...)
		return ts, nil
	}
	var ts []target
	for _, sh := range sel.Shells {
		if !validShell(sh) {
			return nil, fmt.Errorf("%w: %q", ErrUnknownShell, sh)
		}
		ts = append(ts, h.shellTargets(sh)...)
	}
	for _, id := range sel.Harnesses {
		t, _, ok := h.harnessTarget(id)
		if !ok {
			return nil, fmt.Errorf("harness: %s has no hook", id)
		}
		ts = append(ts, t)
	}
	return ts, nil
}

// allTargets gives the user PATH on Windows, each shell, and each harness
// with a hook.
func (h *Hooks) allTargets(withUserPath bool) []target {
	var ts []target
	if withUserPath {
		if t := h.userPathTarget(); t != nil {
			ts = append(ts, t)
		}
	}
	for _, sh := range Shells() {
		ts = append(ts, h.shellTargets(sh)...)
	}
	for _, id := range h.Harnesses() {
		t, _, _ := h.harnessTarget(id)
		ts = append(ts, t)
	}
	return ts
}

// runTargets calls op on each target and keeps a target error in the status.
func runTargets(ctx context.Context, ts []target, op func(target, context.Context) (HookStatus, error)) ([]HookStatus, error) {
	out := make([]HookStatus, 0, len(ts))
	for _, t := range ts {
		st, err := op(t, ctx)
		if err != nil {
			st.Error = err.Error()
		}
		out = append(out, st)
	}
	return out, nil
}

// defaultShell gives the shell of $SHELL. Windows with no $SHELL gives
// PowerShell.
func (h *Hooks) defaultShell() (Shell, bool) {
	if sh, ok := ShellFromEnv(h.opts.Getenv("SHELL")); ok {
		return sh, true
	}
	if h.opts.GOOS == "windows" {
		return Pwsh, true
	}
	return "", false
}

// validShell is true for one of Shells.
func validShell(sh Shell) bool {
	for _, s := range Shells() {
		if s == sh {
			return true
		}
	}
	return false
}

// shellTargets gives the targets of one shell: its start file, or the
// profile of each PowerShell.
func (h *Hooks) shellTargets(sh Shell) []target {
	if sh != Pwsh {
		return []target{h.shellTarget(sh)}
	}
	var ts []target
	for _, p := range PwshProfiles(h.opts.GOOS, h.opts.Documents, h.opts.UserHome, h.onPath) {
		ts = append(ts, h.shellTargetAt(sh, p))
	}
	return ts
}

func (h *Hooks) shellTarget(sh Shell) target {
	return h.shellTargetAt(sh, sh.RCFile(h.opts.UserHome, h.opts.Getenv))
}

func (h *Hooks) shellTargetAt(sh Shell, path string) target {
	return newShellFile(sh, path, h.opts.Self, h.ed)
}

// harnessTarget gives the target of a harness and its config folder.
func (h *Hooks) harnessTarget(id ID) (target, string, bool) {
	switch id {
	case Claude:
		dir := cmp.Or(h.opts.Getenv("CLAUDE_CONFIG_DIR"), filepath.Join(h.opts.UserHome, ".claude"))
		return newClaude(dir, h.opts.Self, h.ed, h.tested(id)), dir, true
	case Codex:
		dir := cmp.Or(h.opts.Getenv("CODEX_HOME"), filepath.Join(h.opts.UserHome, ".codex"))
		return newCodex(dir, appendPath(h.opts.Getenv("PATH"), h.opts.Bin), h.ed, h.tested(id)), dir, true
	}
	return nil, "", false
}

// hasHook is true when a harness has a hook target.
func (h *Hooks) hasHook(id ID) bool {
	for _, x := range h.Harnesses() {
		if x == id {
			return true
		}
	}
	return false
}

// userPathTarget gives the target of the user PATH on Windows, else nil.
func (h *Hooks) userPathTarget() target {
	if h.opts.GOOS != "windows" {
		return nil
	}
	var p *UserPath
	if h.opts.UserPath != nil {
		p = NewUserPath(h.opts.UserPath, h.opts.Getenv, nil, h.opts.Backups, h.opts.Now)
	} else {
		p = newRegistryUserPath(h.opts.Backups)
	}
	if p == nil {
		return nil
	}
	return newUserPathTarget(p, h.opts.Bin, h.opts.DryRun)
}

// tested gives whether the hook of a harness passed a live test.
func (h *Hooks) tested(id ID) bool {
	if v, ok := h.opts.Tested[id]; ok {
		return v
	}
	switch id {
	case Claude:
		return ClaudeTested
	case Codex:
		return CodexTested
	}
	return false
}

// program is the command name that the notes name.
func (h *Hooks) program() string {
	if len(h.opts.Self) == 0 {
		return "toolbed"
	}
	name := filepath.Base(h.opts.Self[0])
	return strings.TrimSuffix(name, ".exe")
}

// onPath is true when a program of this name is on PATH.
func (h *Hooks) onPath(name string) bool {
	for _, dir := range filepath.SplitList(h.opts.Getenv("PATH")) {
		if dir == "" {
			continue
		}
		if _, err := exec.LookPath(filepath.Join(dir, name)); err == nil {
			return true
		}
	}
	return false
}

// appendPath puts dir at the end of path, when path does not have it.
func appendPath(path, dir string) string {
	if dir == "" {
		return path
	}
	list := filepath.SplitList(path)
	for _, p := range list {
		if p == dir {
			return path
		}
	}
	return strings.Join(append(list, dir), string(os.PathListSeparator))
}

func dirExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

// harnessLabel is the user name of a harness, for the notes of Setup.
func harnessLabel(id ID) string {
	switch id {
	case Claude:
		return "Claude"
	case Codex:
		return "Codex"
	}
	return string(id)
}

// shellFinding checks one shell file.
func (h *Hooks) shellFinding(ctx context.Context, sh, mine Shell, t target) ([]HookFinding, error) {
	st, err := t.Status(ctx)
	if err != nil {
		return nil, err
	}
	f := HookFinding{Area: "shell", Subject: h.tilde(st.File), Problem: true}
	add := func(ctx context.Context) error { _, err := t.Add(ctx); return err }
	var out []HookFinding
	switch st.State {
	case HookMissing:
		if sh != mine {
			return nil, nil
		}
		f.Problem = false
		f.Text, f.Fix = "no toolbed block: the tools folder is not on the PATH of your shell", h.program()+" hook add"
	case HookInstalled:
		f.Problem = false
		f.Text = "one block"
		out = h.profileFindings(sh)
	case HookBroken:
		f.Text, f.Fix = "a block has no end marker", "fix the file by hand"
	case HookDuplicate:
		f.Text, f.Fix = st.Note, h.program()+" hook add --shell "+string(sh)
		f.fix = add
	default:
		f.Text, f.Fix = "the block runs another program", h.program()+" hook add --shell "+string(sh)
		f.fix = add
	}
	return append(out, f), nil
}

// userPathFindings checks that the tools folder is the last entry of the
// user PATH.
func (h *Hooks) userPathFindings(ctx context.Context, t target) ([]HookFinding, error) {
	st, err := t.Status(ctx)
	if err != nil {
		return nil, err
	}
	f := HookFinding{Area: "path", Subject: st.File, Text: "the tools folder is the last entry"}
	if st.State != HookInstalled {
		f.Problem, f.Text, f.Fix = true, "the tools folder is not the last entry of the user PATH", h.program()+" hook add"
		f.fix = func(ctx context.Context) error {
			if _, err := t.Remove(ctx); err != nil {
				return err
			}
			_, err := t.Add(ctx)
			return err
		}
	}
	return []HookFinding{f}, nil
}

// profileFindings gives a note when a login bash reads ~/.bash_profile,
// and that file does not read ~/.bashrc.
func (h *Hooks) profileFindings(sh Shell) []HookFinding {
	if sh != Bash {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(h.opts.UserHome, ".bash_profile"))
	if err != nil || strings.Contains(string(data), ".bashrc") {
		return nil
	}
	return []HookFinding{{Area: "shell", Subject: "~/.bash_profile",
		Text: "it does not read ~/.bashrc, so a login shell does not get the block", Fix: "add to ~/.bash_profile: . ~/.bashrc"}}
}

// harnessFindings checks the hook of one harness.
func (h *Hooks) harnessFindings(ctx context.Context, id ID, t target) ([]HookFinding, error) {
	st, err := t.Status(ctx)
	if err != nil {
		return nil, err
	}
	f := HookFinding{Area: string(id), Problem: true, Fix: h.program() + " hook add --harness " + string(id)}
	add := func(ctx context.Context) error { _, err := t.Add(ctx); return err }
	switch {
	case st.State == HookInstalled:
		f.Problem, f.Text, f.Fix = false, "hook present", ""
	case st.State == HookUntested:
		f.Problem, f.Text, f.Fix = false, "hook present; not tested in a live session yet", ""
	case st.State == HookMissing && !h.tested(id):
		f.Problem, f.Text, f.Fix = false, "no hook; the hook is not tested yet", h.program()+" exec -- "+string(id)
	case st.State == HookMissing:
		f.Text = "no hook"
		f.fix = add
	default:
		f.Text = string(st.State) + noteText(st.Note)
		f.fix = add
	}
	return []HookFinding{f}, nil
}

// tilde writes a path in the user home with ~.
func (h *Hooks) tilde(p string) string {
	if h.opts.UserHome != "" && strings.HasPrefix(p, h.opts.UserHome+string(filepath.Separator)) {
		return "~" + p[len(h.opts.UserHome):]
	}
	return p
}

func noteText(note string) string {
	if note == "" {
		return ""
	}
	return " (" + note + ")"
}
