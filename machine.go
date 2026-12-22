package toolbed

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"time"
)

// linkStamp is the cheap facts of the local copy of one tool: its real
// path, size and mtime, and the version and the manager that the owner
// lookup gave for that file.
type linkStamp struct {
	Target  string    `json:"target"`
	Size    int64     `json:"size"`
	MTime   time.Time `json:"mtime"`
	Version string    `json:"version,omitempty"`
	Manager string    `json:"manager,omitempty"`
}

// skillSeen is the fresh hash of one skill at the last sync.
type skillSeen struct {
	Tool    string    `json:"tool"`
	Fresh   string    `json:"fresh"`
	Version string    `json:"version,omitempty"`
	At      time.Time `json:"at"`
}

// machineState is <home>/cache/machine.json: the facts of this machine
// only. Links are the stamps of the local copies, Seen the mismatches that
// a notice showed, Kept the locked version that pin --keep kept for each
// tool, Skills the fresh hash of each skill at the last sync, and Products
// the path of each copy that Exact installed, by name@version. The file is
// safe to delete: the next call makes it again.
type machineState struct {
	Version      int                  `json:"version"`
	Links        map[string]linkStamp `json:"links"`
	Seen         map[string]time.Time `json:"seen"`
	Kept         map[string]string    `json:"kept"`
	Skills       map[string]skillSeen `json:"skills,omitempty"`
	SkillEntries map[string]string    `json:"skill_entries,omitempty"`
	Products     map[string]string    `json:"products,omitempty"`
	path         string
	dirty        bool
}

// loadMachine reads the machine state. A missing file or a file that does
// not parse gives an empty state.
func loadMachine(path string) (*machineState, error) {
	m := &machineState{path: path}
	data, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return nil, fmt.Errorf("read %s: %w", path, err)
	default:
		if json.Unmarshal(data, m) != nil || m.Version != 1 {
			*m = machineState{path: path}
		}
	}
	m.Version = 1
	if m.Links == nil {
		m.Links = map[string]linkStamp{}
	}
	if m.Seen == nil {
		m.Seen = map[string]time.Time{}
	}
	if m.Kept == nil {
		m.Kept = map[string]string{}
	}
	if m.Skills == nil {
		m.Skills = map[string]skillSeen{}
	}
	return m, nil
}

// seeSkill records the fresh hash of a skill at the last sync.
func (m *machineState) seeSkill(skill string, s skillSeen) {
	s.At = s.At.UTC()
	if old, ok := m.Skills[skill]; ok && old.Tool == s.Tool && old.Fresh == s.Fresh && old.Version == s.Version {
		return
	}
	m.Skills[skill] = s
	m.dirty = true
}

// setSkillEntries records the skill folder entries of the last scan, import,
// or undo.
func (m *machineState) setSkillEntries(entries map[string]string) {
	if entries == nil {
		entries = map[string]string{}
	}
	if mapsEqual(entries, m.SkillEntries) {
		return
	}
	m.SkillEntries = entries
	m.dirty = true
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// save writes the state when it changed.
func (m *machineState) save() error {
	if !m.dirty {
		return nil
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return fmt.Errorf("encode %s: %w", m.path, err)
	}
	if err := writeFileMode(m.path, append(data, '\n'), 0o600); err != nil {
		return err
	}
	m.dirty = false
	return nil
}

// changed is the cheap check: true when the real target, the size or the
// mtime of the copy differ from the stamp. Only then must the caller run
// the owner lookup.
func (m *machineState) changed(tool string, real string, fi fs.FileInfo) bool {
	s, ok := m.Links[tool]
	return !ok || s.Target != real || s.Size != fi.Size() || !s.MTime.Equal(fi.ModTime())
}

// stamp records the facts of the copy of a tool.
func (m *machineState) stamp(tool, real string, fi fs.FileInfo, version, mgr string) {
	m.Links[tool] = linkStamp{Target: real, Size: fi.Size(), MTime: fi.ModTime().UTC(), Version: version, Manager: mgr}
	m.dirty = true
}

// see records the first time that a notice showed a mismatch. It gives
// false when it was seen before.
func (m *machineState) see(id string, now time.Time) bool {
	if _, ok := m.Seen[id]; ok {
		return false
	}
	m.Seen[id] = now.UTC()
	m.dirty = true
	return true
}

// keep records or clears the version that pin --keep kept.
func (m *machineState) keep(tool, version string) {
	if m.Kept[tool] == version {
		return
	}
	if version == "" {
		delete(m.Kept, tool)
	} else {
		m.Kept[tool] = version
	}
	m.dirty = true
}

// product records a copy that Exact installed, so a prune can keep it.
func (m *machineState) product(c ExactCopy) {
	if m.Products == nil {
		m.Products = map[string]string{}
	}
	m.Products[c.Name+"@"+c.Version] = c.Path
	m.dirty = true
}
