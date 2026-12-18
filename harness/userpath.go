package harness

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/trebi-ai/agent-toolbed/internal/fileedit"
)

// ValueStore reads and writes the values of one registry key. The product
// gives HKCU\Environment; a test gives a map.
type ValueStore interface {
	Value(name string) (val string, kind uint32, ok bool, err error)
	SetValue(name, val string, kind uint32) error
	DeleteValue(name string) error
}

// UserPath edits the Path value of the user environment of Windows. It
// never uses setx, which cuts a value at 1024 characters.
type UserPath struct {
	store     ValueStore
	getenv    func(string) string
	broadcast func() error
	backups   string
	now       func() time.Time
}

// userPathTarget is the folder at the end of the user PATH, as a Target.
type userPathTarget struct {
	path *UserPath
	dir  string
	dry  bool
}

// The registry value kinds that the Path value uses.
const (
	RegSZ       uint32 = 1
	RegExpandSZ uint32 = 2
)

// UserPathFile names the value in a Status.
const UserPathFile = `HKCU\Environment\Path`

const pathValue = "Path"

var envRef = regexp.MustCompile(`%([^%]+)%`)

// NewUserPath makes a UserPath. getenv expands %VAR% and gives
// USERPROFILE; broadcast tells the running programs that the environment
// changed (nil does nothing); now nil is time.Now.
func NewUserPath(store ValueStore, getenv func(string) string, broadcast func() error, backups string, now func() time.Time) *UserPath {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	if broadcast == nil {
		broadcast = func() error { return nil }
	}
	if now == nil {
		now = time.Now
	}
	return &UserPath{store: store, getenv: getenv, broadcast: broadcast, backups: backups, now: now}
}

// Has is true when an entry of the value is dir, after %VAR% expansion,
// with no case and no final \.
func (p *UserPath) Has(dir string) (bool, error) {
	val, _, _, err := p.read()
	if err != nil {
		return false, err
	}
	for _, e := range strings.Split(val, ";") {
		if p.same(e, dir) {
			return true, nil
		}
	}
	return false, nil
}

// Last is true when the last entry that is not empty is dir.
func (p *UserPath) Last(dir string) (bool, error) {
	val, _, _, err := p.read()
	if err != nil {
		return false, err
	}
	entries := strings.Split(strings.TrimRight(val, ";"), ";")
	return p.same(entries[len(entries)-1], dir), nil
}

// Append adds dir at the end, when the value does not have it. A dir in
// the user profile goes in as %USERPROFILE%\…, when the value kind
// expands it.
func (p *UserPath) Append(dir string) (bool, error) {
	if has, err := p.Has(dir); err != nil || has {
		return false, err
	}
	val, kind, ok, err := p.read()
	if err != nil {
		return false, err
	}
	if !ok {
		kind = RegExpandSZ
	}
	entry := dir
	if prof := p.getenv("USERPROFILE"); kind == RegExpandSZ && prof != "" && hasPrefixFold(dir, prof+`\`) {
		entry = `%USERPROFILE%` + dir[len(prof):]
	}
	next := entry
	if val != "" {
		next = val + ";" + entry
	}
	return true, p.write(val, ok, next, kind)
}

// Remove removes each entry that is dir, and changes no other entry. A
// value with no entry left goes.
func (p *UserPath) Remove(dir string) (bool, error) {
	val, kind, ok, err := p.read()
	if err != nil || !ok {
		return false, err
	}
	var keep []string
	for _, e := range strings.Split(val, ";") {
		if !p.same(e, dir) {
			keep = append(keep, e)
		}
	}
	next := strings.Join(keep, ";")
	if next == val {
		return false, nil
	}
	return true, p.write(val, ok, next, kind)
}

func (p *UserPath) read() (string, uint32, bool, error) {
	val, kind, ok, err := p.store.Value(pathValue)
	if err != nil {
		return "", 0, false, fmt.Errorf("user PATH: %w", err)
	}
	return val, kind, ok, nil
}

// write backs up the old value, writes the new one, and tells the
// running programs.
func (p *UserPath) write(old string, existed bool, val string, kind uint32) error {
	dir := filepath.Join(p.backups, p.now().Format(fileedit.BackupStamp))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("user PATH: backup: %w", err)
	}
	if existed {
		if err := os.WriteFile(filepath.Join(dir, "HKCU-Environment-Path.txt"), []byte(old), 0o600); err != nil {
			return fmt.Errorf("user PATH: backup: %w", err)
		}
	}
	var err error
	if val == "" {
		err = p.store.DeleteValue(pathValue)
	} else {
		err = p.store.SetValue(pathValue, val, kind)
	}
	if err != nil {
		return fmt.Errorf("user PATH: %w", err)
	}
	if err := p.broadcast(); err != nil {
		return fmt.Errorf("user PATH: tell the programs: %w", err)
	}
	return nil
}

// same compares an entry and a folder after %VAR% expansion, with no case
// and no final \ or /.
func (p *UserPath) same(entry, dir string) bool {
	clean := func(s string) string { return strings.TrimRight(strings.TrimSpace(s), `\/`) }
	expanded := envRef.ReplaceAllStringFunc(entry, func(m string) string {
		if v := p.getenv(m[1 : len(m)-1]); v != "" {
			return v
		}
		return m
	})
	e := clean(expanded)
	return e != "" && strings.EqualFold(e, clean(dir))
}

// newUserPathTarget makes the target that puts dir at the end of the user
// PATH. With dry it writes nothing.
func newUserPathTarget(p *UserPath, dir string, dry bool) *userPathTarget {
	return &userPathTarget{path: p, dir: dir, dry: dry}
}

func (t *userPathTarget) Name() string { return "user-path" }

func (t *userPathTarget) Add(_ context.Context) (HookStatus, error) {
	if t.dry {
		has, err := t.path.Has(t.dir)
		st := t.status(HookInstalled)
		st.Changed = !has
		return st, err
	}
	changed, err := t.path.Append(t.dir)
	if err != nil {
		return t.status(HookMissing), err
	}
	st := t.status(HookInstalled)
	st.Changed = changed
	return st, nil
}

func (t *userPathTarget) Remove(_ context.Context) (HookStatus, error) {
	if t.dry {
		has, err := t.path.Has(t.dir)
		st := t.status(HookMissing)
		st.Changed = has
		return st, err
	}
	changed, err := t.path.Remove(t.dir)
	if err != nil {
		return t.status(HookInstalled), err
	}
	st := t.status(HookMissing)
	st.Changed = changed
	return st, nil
}

// Status is installed when the folder is the last entry, outdated when it
// is there but not last, else missing.
func (t *userPathTarget) Status(_ context.Context) (HookStatus, error) {
	has, err := t.path.Has(t.dir)
	if err != nil || !has {
		return t.status(HookMissing), err
	}
	last, err := t.path.Last(t.dir)
	if err != nil {
		return t.status(HookMissing), err
	}
	if !last {
		st := t.status(HookOutdated)
		st.Note = "the folder is not the last entry of the user PATH"
		return st, nil
	}
	return t.status(HookInstalled), nil
}

func (t *userPathTarget) status(s HookState) HookStatus {
	return HookStatus{Target: t.Name(), File: UserPathFile, State: s}
}

func hasPrefixFold(s, prefix string) bool {
	return len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix)
}
