package harness

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Placed is the record of the entries that the tool writes outside its home:
// skill links in harness folders, MCP entries in harness configs, links to
// the global instructions, and exclude files of repositories. harness does
// not lock. The root package holds the write lock around each
// load-change-save of the record.
type Placed struct {
	Version      int                 `json:"version"`
	Skills       []PlacedSkill       `json:"skills"`
	MCP          []PlacedMCP         `json:"mcp"`
	Excludes     []PlacedExclude     `json:"excludes,omitempty"`
	Instructions []PlacedInstruction `json:"instructions,omitempty"`
	path         string
}

// PlacedSkill is one skill link in a harness folder. Link is the absolute
// path of the link. Target is the copy in the skill store. Project is the
// repository root of a project link.
type PlacedSkill struct {
	Link    string `json:"link"`
	Target  string `json:"target"`
	Tool    string `json:"tool"`
	Skill   string `json:"skill"`
	Project string `json:"project,omitempty"`
	Copy    bool   `json:"copy,omitempty"`
}

// PlacedMCP is one MCP entry that the tool wrote into a harness config.
// SHA256 is the hash of the entry value that the tool wrote.
type PlacedMCP struct {
	Harness ID     `json:"harness"`
	File    string `json:"file"`
	Name    string `json:"name"`
	Tool    string `json:"tool"`
	SHA256  string `json:"sha256"`
}

// PlacedExclude is a .git/info/exclude file that holds the marked block of
// the tool.
type PlacedExclude struct {
	Repo string `json:"repo"`
	File string `json:"file"`
}

// PlacedInstruction is one link from the global instruction file of a
// harness to the one copy. Link is the path of the harness file. Copy marks
// a Windows copy in place of a link; SHA256 is then the hash of the copy.
type PlacedInstruction struct {
	Harness ID     `json:"harness"`
	Link    string `json:"link"`
	Target  string `json:"target"`
	Copy    bool   `json:"copy,omitempty"`
	SHA256  string `json:"sha256,omitempty"`
}

// ErrPlacedVersion means that placed.json has a version this build does not
// know.
var ErrPlacedVersion = errors.New("harness: placed.json version not known")

// LoadPlaced reads the record at path. A missing file gives an empty record
// with Version 1.
func LoadPlaced(path string) (*Placed, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return &Placed{Version: 1, Skills: []PlacedSkill{}, MCP: []PlacedMCP{}, path: path}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	var p Placed
	if err := json.Unmarshal(data, &p); err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	if p.Version != 1 {
		return nil, fmt.Errorf("%s: %w: %d", path, ErrPlacedVersion, p.Version)
	}
	p.path = path
	if p.Skills == nil {
		p.Skills = []PlacedSkill{}
	}
	if p.MCP == nil {
		p.MCP = []PlacedMCP{}
	}
	return &p, nil
}

// Path gives the file of the record.
func (p *Placed) Path() string { return p.path }

// Save writes the record through a temporary file and a rename, with mode
// 0600 and sorted entries. Two saves of the same record write the same bytes.
func (p *Placed) Save() error {
	if err := os.MkdirAll(filepath.Dir(p.path), 0o700); err != nil {
		return fmt.Errorf("save %s: %w", p.path, err)
	}
	slices.SortFunc(p.Skills, func(a, b PlacedSkill) int { return strings.Compare(a.Link, b.Link) })
	slices.SortFunc(p.MCP, func(a, b PlacedMCP) int {
		return cmpPlacedMCP(a, b)
	})
	slices.SortFunc(p.Excludes, func(a, b PlacedExclude) int {
		return cmpPlacedExclude(a, b)
	})
	slices.SortFunc(p.Instructions, func(a, b PlacedInstruction) int { return strings.Compare(a.Link, b.Link) })
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return fmt.Errorf("save %s: %w", p.path, err)
	}
	data = append(data, '\n')
	if err := writeFileAtomic(p.path, data, 0o600); err != nil {
		return fmt.Errorf("save %s: %w", p.path, err)
	}
	return nil
}

// Skill gives the skill link of link.
func (p *Placed) Skill(link string) (PlacedSkill, bool) {
	for _, s := range p.Skills {
		if s.Link == link {
			return s, true
		}
	}
	return PlacedSkill{}, false
}

// SetSkill adds or replaces the skill link of s.Link.
func (p *Placed) SetSkill(s PlacedSkill) {
	for i := range p.Skills {
		if p.Skills[i].Link == s.Link {
			p.Skills[i] = s
			return
		}
	}
	p.Skills = append(p.Skills, s)
}

// DropSkill removes the skill link of link and reports whether it was there.
func (p *Placed) DropSkill(link string) bool {
	i := slices.IndexFunc(p.Skills, func(s PlacedSkill) bool { return s.Link == link })
	if i < 0 {
		return false
	}
	p.Skills = slices.Delete(p.Skills, i, i+1)
	return true
}

// OwnsLink is true when the record has the link, or when the link is a
// symbolic link whose target is below store. A link to the store is owned
// even when the record is lost.
func (p *Placed) OwnsLink(link, store string) bool {
	if _, ok := p.Skill(link); ok {
		return true
	}
	target, err := os.Readlink(link)
	if err != nil {
		return false
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(link), target)
	}
	rel, err := filepath.Rel(absPath(store), absPath(target))
	if err != nil || filepath.IsAbs(rel) || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}

// MCPEntry gives the MCP entry of a harness and name.
func (p *Placed) MCPEntry(h ID, name string) (PlacedMCP, bool) {
	for _, m := range p.MCP {
		if m.Harness == h && m.Name == name {
			return m, true
		}
	}
	return PlacedMCP{}, false
}

// SetMCP adds or replaces the MCP entry of the harness and name.
func (p *Placed) SetMCP(m PlacedMCP) {
	for i := range p.MCP {
		if p.MCP[i].Harness == m.Harness && p.MCP[i].Name == m.Name {
			p.MCP[i] = m
			return
		}
	}
	p.MCP = append(p.MCP, m)
}

// DropMCP removes the MCP entry of a harness and name and reports whether it
// was there.
func (p *Placed) DropMCP(h ID, name string) bool {
	i := slices.IndexFunc(p.MCP, func(m PlacedMCP) bool { return m.Harness == h && m.Name == name })
	if i < 0 {
		return false
	}
	p.MCP = slices.Delete(p.MCP, i, i+1)
	return true
}

// SetExclude adds or replaces the exclude file of e.Repo.
func (p *Placed) SetExclude(e PlacedExclude) {
	for i := range p.Excludes {
		if p.Excludes[i].Repo == e.Repo {
			p.Excludes[i] = e
			return
		}
	}
	p.Excludes = append(p.Excludes, e)
}

// DropExclude removes the exclude file of repo and reports whether it was
// there.
func (p *Placed) DropExclude(repo string) bool {
	i := slices.IndexFunc(p.Excludes, func(e PlacedExclude) bool { return e.Repo == repo })
	if i < 0 {
		return false
	}
	p.Excludes = slices.Delete(p.Excludes, i, i+1)
	return true
}

// Instruction gives the record of the instruction link of link.
func (p *Placed) Instruction(link string) (PlacedInstruction, bool) {
	for _, i := range p.Instructions {
		if i.Link == link {
			return i, true
		}
	}
	return PlacedInstruction{}, false
}

// SetInstruction adds or replaces the record of the link of i.Link.
func (p *Placed) SetInstruction(i PlacedInstruction) {
	for n := range p.Instructions {
		if p.Instructions[n].Link == i.Link {
			p.Instructions[n] = i
			return
		}
	}
	p.Instructions = append(p.Instructions, i)
}

// DropInstruction removes the record of the instruction link of link and
// reports whether it was there.
func (p *Placed) DropInstruction(link string) bool {
	i := slices.IndexFunc(p.Instructions, func(r PlacedInstruction) bool { return r.Link == link })
	if i < 0 {
		return false
	}
	p.Instructions = slices.Delete(p.Instructions, i, i+1)
	return true
}

func cmpPlacedMCP(a, b PlacedMCP) int {
	if c := strings.Compare(string(a.Harness), string(b.Harness)); c != 0 {
		return c
	}
	if c := strings.Compare(a.File, b.File); c != 0 {
		return c
	}
	return strings.Compare(a.Name, b.Name)
}

func cmpPlacedExclude(a, b PlacedExclude) int {
	if c := strings.Compare(a.Repo, b.Repo); c != 0 {
		return c
	}
	return strings.Compare(a.File, b.File)
}

func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".placed-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer func() { _ = os.Remove(tmp) }() // the rename removes it
	if err := f.Chmod(mode); err != nil {
		_ = f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
