package harness

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"

	agentwire "github.com/trebi-ai/agent-wire"
)

// Facts gives the vendor facts of the harnesses: their config folders, their
// skill folders, their user MCP files, and their global instruction files.
// The values come from agent-wire.
type Facts struct {
	userHome string
	goos     string
	getenv   func(string) string

	// fakeFolders, fakeInstalled, and fakeDedup replace the vendor facts in
	// tests. A nil map reads the real value.
	fakeFolders   []SkillFolder
	fakeInstalled map[ID]bool
	fakeDedup     map[ID]bool
}

// SkillFolder is one folder where a harness reads skills. Own is the harness
// that owns the folder, when one does. Readers lists each harness that reads
// the folder. Project marks a folder below a repository root.
type SkillFolder struct {
	Path       string   `json:"path"`
	Readers    []ID     `json:"readers"`
	Own        ID       `json:"own,omitempty"`
	Vendor     []string `json:"vendor,omitempty"`
	VendorOnly bool     `json:"vendor_only,omitempty"`
	Project    bool     `json:"project,omitempty"`
}

// MCPFile is the user MCP file of one harness or desktop app. Wire holds the
// file facts that the MCP reader and writer methods take.
type MCPFile struct {
	Harness ID     `json:"harness"`
	Path    string `json:"path"`
	Format  string `json:"format"`
	Key     string `json:"key"`
	Shape   string `json:"shape"`
	wire    agentwire.UserMCP
}

// NewFacts gives the facts for a user home and a goos. An empty goos is
// runtime.GOOS. A nil getenv reads no env var.
func NewFacts(userHome, goos string, getenv func(string) string) Facts {
	if goos == "" {
		goos = runtime.GOOS
	}
	return Facts{userHome: userHome, goos: goos, getenv: getenv}
}

// ConfigDir gives the config folder of id. ClaudeDesktop gives its app folder.
func (f Facts) ConfigDir(id ID) string {
	if id == ClaudeDesktop {
		return agentwire.AppConfigDir(agentwire.MCPAppClaudeDesktop, f.userHome, f.goos, f.getenv)
	}
	h, ok := id.wire()
	if !ok {
		return ""
	}
	return agentwire.UserConfigDir(h, f.userHome, f.getenv)
}

// Installed is true when the config folder of id exists.
func (f Facts) Installed(id ID) bool {
	if f.fakeInstalled != nil {
		return f.fakeInstalled[id]
	}
	dir := f.ConfigDir(id)
	if dir == "" {
		return false
	}
	_, err := os.Stat(dir)
	return err == nil
}

// InstalledIDs gives the installed harnesses in IDs order.
func (f Facts) InstalledIDs() []ID {
	var out []ID
	for _, id := range IDs() {
		if f.Installed(id) {
			out = append(out, id)
		}
	}
	return out
}

// SkillFolders gives the user skill folders of each harness that agent-wire
// knows, as absolute paths, one entry for each path.
func (f Facts) SkillFolders() []SkillFolder { return f.skillFolders("", false) }

// HasSkillFolder reports whether id reads a skill folder that toolbed can
// write.
func (f Facts) HasSkillFolder(id ID) bool {
	for _, folder := range f.SkillFolders() {
		if folder.VendorOnly {
			continue
		}
		if slices.Contains(folder.Readers, id) {
			return true
		}
	}
	return false
}

// ProjectSkillFolders gives the project skill folders below root, as absolute
// paths, one entry for each path.
func (f Facts) ProjectSkillFolders(root string) []SkillFolder { return f.skillFolders(root, true) }

// Dedups is true when id shows a skill name one time when two folders that it
// reads hold that name.
func (f Facts) Dedups(id ID) bool {
	if f.fakeDedup != nil {
		return f.fakeDedup[id]
	}
	h, ok := id.wire()
	return ok && agentwire.SkillDedup(h)
}

// MCPFile gives the user MCP file of id. OMP has no file here.
func (f Facts) MCPFile(id ID) (MCPFile, bool) {
	if id == OMP {
		return MCPFile{}, false
	}
	var (
		facts agentwire.UserMCP
		ok    bool
	)
	if id == ClaudeDesktop {
		facts, ok = agentwire.AppMCPFile(agentwire.MCPAppClaudeDesktop, f.goos)
	} else {
		h, hok := id.wire()
		if !hok {
			return MCPFile{}, false
		}
		facts, ok = agentwire.UserMCPFile(h)
	}
	if !ok {
		return MCPFile{}, false
	}
	return MCPFile{Harness: id, Path: agentwire.UserMCPPath(facts, f.userHome, f.goos, f.getenv),
		Format: facts.Format, Key: facts.Key, Shape: string(facts.Shape), wire: facts}, true
}

// InstructionPath gives the global instruction file of id, with its env
// override. ClaudeDesktop and Cursor give false.
func (f Facts) InstructionPath(id ID) (string, bool) {
	h, ok := id.wire()
	if !ok {
		return "", false
	}
	return agentwire.UserMemoryPath(h, f.userHome, f.getenv)
}

// skillFolders unions the skill folders of all known harnesses. Project
// selects the folders below root.
func (f Facts) skillFolders(root string, project bool) []SkillFolder {
	if f.fakeFolders != nil {
		var out []SkillFolder
		for _, sf := range f.fakeFolders {
			if sf.Project != project {
				continue
			}
			sf.Readers = slices.Clone(sf.Readers)
			sf.Vendor = slices.Clone(sf.Vendor)
			out = append(out, sf)
		}
		return out
	}
	var out []SkillFolder
	index := map[string]int{}
	for _, id := range IDs() {
		h, ok := id.wire()
		if !ok {
			continue
		}
		dir := agentwire.UserConfigDir(h, f.userHome, f.getenv)
		for _, sf := range agentwire.SkillFolders(h) {
			path, own, ok := f.skillFolderPath(id, sf, dir, root, project)
			if !ok {
				continue
			}
			path = absPath(path)
			i, seen := index[path]
			if !seen {
				i = len(out)
				index[path] = i
				out = append(out, SkillFolder{Path: path, Own: own, Project: project})
			}
			folder := &out[i]
			if folder.Own == "" && own != "" {
				folder.Own = own
			}
			if !slices.Contains(folder.Readers, id) {
				folder.Readers = append(folder.Readers, id)
			}
			for _, v := range sf.Vendor {
				if !slices.Contains(folder.Vendor, v) {
					folder.Vendor = append(folder.Vendor, v)
				}
			}
			folder.VendorOnly = folder.VendorOnly || sf.VendorOnly
		}
	}
	return out
}

// skillFolderPath gives the path and owner of one agent-wire skill folder.
func (f Facts) skillFolderPath(id ID, sf agentwire.SkillFolder, dir, root string, project bool) (string, ID, bool) {
	if project {
		if sf.Project == "" {
			return "", "", false
		}
		if sf.Shared {
			return filepath.Join(root, sf.Project), "", true
		}
		return filepath.Join(root, sf.Project), id, true
	}
	switch {
	case sf.Home != "":
		return filepath.Join(dir, sf.Home), id, true
	case sf.User != "":
		return filepath.Join(f.userHome, sf.User), "", true
	}
	return "", "", false
}

// Reads is true when id reads the folder.
func (s SkillFolder) Reads(id ID) bool { return slices.Contains(s.Readers, id) }

// wire gives the agent-wire harness of id. ClaudeDesktop has none.
func (id ID) wire() (agentwire.Harness, bool) {
	switch id {
	case Claude:
		return agentwire.Claude, true
	case Codex:
		return agentwire.Codex, true
	case OpenCode:
		return agentwire.OpenCode, true
	case OMP:
		return agentwire.OMP, true
	case Grok:
		return agentwire.Grok, true
	case Pi:
		return agentwire.Pi, true
	case Cursor:
		return agentwire.Cursor, true
	}
	return "", false
}

func absPath(p string) string {
	if a, err := filepath.Abs(p); err == nil {
		return a
	}
	return filepath.Clean(p)
}
