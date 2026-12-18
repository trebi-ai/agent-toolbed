package toolbed

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/trebi-ai/agent-toolbed/harness"
)

// SkillEntryKind names what one entry in a harness skill folder is.
type SkillEntryKind string

// The kinds of skill folder entry.
const (
	EntryFolder   SkillEntryKind = "folder"
	EntryStub     SkillEntryKind = "stub"
	EntryLink     SkillEntryKind = "link"
	EntryProduct  SkillEntryKind = "product"
	EntryExternal SkillEntryKind = "external"
	EntryBroken   SkillEntryKind = "broken"
	EntryNotSkill SkillEntryKind = "not_skill"
	EntryVendor   SkillEntryKind = "vendor"
	EntryManaged  SkillEntryKind = "managed"
)

// SkillEntry is one thing in a harness skill folder.
type SkillEntry struct {
	Path      string         `json:"path"`
	Folder    string         `json:"folder"`
	Harnesses []harness.ID   `json:"harnesses"`
	Kind      SkillEntryKind `json:"kind"`
	Target    string         `json:"target,omitempty"`
	Real      string         `json:"real,omitempty"`
	Hash      string         `json:"hash,omitempty"`
	Name      string         `json:"name,omitempty"`
	Pointer   string         `json:"pointer,omitempty"`
	Product   string         `json:"product,omitempty"`
	Files     int            `json:"files,omitempty"`
	Bytes     int64          `json:"bytes,omitempty"`
	ModTime   time.Time      `json:"mod_time"`
	Note      string         `json:"note,omitempty"`
}

// SkillGroupKind names what a group of entries with one name is.
type SkillGroupKind string

// The kinds of skill group.
const (
	GroupSame       SkillGroupKind = "same"
	GroupConflict   SkillGroupKind = "conflict"
	GroupOneHarness SkillGroupKind = "one_harness"
	GroupProduct    SkillGroupKind = "product"
	GroupBroken     SkillGroupKind = "broken"
	GroupNotSkill   SkillGroupKind = "not_skill"
	GroupVendor     SkillGroupKind = "vendor"
	GroupManaged    SkillGroupKind = "managed"
)

// SkillGroupKinds gives each group kind, in a fixed order.
func SkillGroupKinds() []SkillGroupKind {
	return []SkillGroupKind{GroupSame, GroupConflict, GroupOneHarness, GroupProduct,
		GroupBroken, GroupNotSkill, GroupVendor, GroupManaged}
}

// SkillGroup is the entries that share one skill name.
type SkillGroup struct {
	Name      string         `json:"name"`
	Kind      SkillGroupKind `json:"kind"`
	Entries   []SkillEntry   `json:"entries"`
	Hashes    []string       `json:"hashes,omitempty"`
	Harnesses []harness.ID   `json:"harnesses"`
	Twice     []harness.ID   `json:"twice,omitempty"`
	Pointer   string         `json:"pointer,omitempty"`
	Note      string         `json:"note,omitempty"`
}

// ScanOptions configures ScanSkills.
type ScanOptions struct {
	// Project adds the project skill folders of the repository of WorkDir.
	Project bool
	// Record writes the entry kinds to the machine state.
	Record bool
}

// SkillScan is the result of ScanSkills.
type SkillScan struct {
	Folders []harness.SkillFolder  `json:"folders"`
	Groups  []SkillGroup           `json:"groups"`
	Counts  map[SkillGroupKind]int `json:"counts"`
}

const (
	maxScanEntries = 2000
	maxScanBytes   = 64 << 20
)

var pointerLine = regexp.MustCompile("`([^`]+)`")

// scanState holds the limits and inputs of one skill scan.
type scanState struct {
	facts       harness.Facts
	placed      *harness.Placed
	installed   map[harness.ID]bool
	harnessDirs []string
	productDirs []productDir
	userHome    string
	entries     int
	hashedBytes int64
	limited     bool
}

type productDir struct {
	path  string
	label string
}

type namedEntry struct {
	name  string
	entry SkillEntry
}

// ScanSkills reads each skill folder of each installed harness and groups
// the entries by name. It follows links and one-line stubs, hashes the
// content, and changes no file.
func (b *Bed) ScanSkills(ctx context.Context, o ScanOptions) (SkillScan, error) { //nolint:gocyclo // one branch per folder and record option
	if err := ctx.Err(); err != nil {
		return SkillScan{}, err
	}
	s, err := b.newScanState(ctx, o)
	if err != nil {
		return SkillScan{}, err
	}
	scan := SkillScan{Folders: []harness.SkillFolder{}, Groups: []SkillGroup{}, Counts: map[SkillGroupKind]int{}}
	folders := s.facts.SkillFolders()
	if o.Project && b.repoPath != "" {
		folders = append(folders, s.facts.ProjectSkillFolders(filepath.Dir(b.repoPath))...)
	}
	var entries []namedEntry
	for _, folder := range folders {
		if err := ctx.Err(); err != nil {
			return SkillScan{}, err
		}
		st, err := os.Stat(folder.Path)
		if err != nil || !st.IsDir() {
			continue
		}
		readers := installedReaders(folder.Readers, s.installed)
		if len(readers) == 0 {
			continue
		}
		folder.Readers = readers
		scan.Folders = append(scan.Folders, folder)
		got, err := s.scanFolder(ctx, folder)
		if err != nil {
			if ctx.Err() != nil {
				return SkillScan{}, ctx.Err()
			}
			continue
		}
		entries = append(entries, got...)
	}
	scan.Groups = s.group(entries)
	for _, g := range scan.Groups {
		scan.Counts[g.Kind]++
	}
	if o.Record && !b.dryRun {
		if err := b.recordSkillEntries(ctx, scanEntryKinds(scan)); err != nil {
			return SkillScan{}, err
		}
	}
	return scan, nil
}

// scanEntryKinds maps each entry path to its kind.
func scanEntryKinds(scan SkillScan) map[string]string {
	out := map[string]string{}
	for _, g := range scan.Groups {
		for _, e := range g.Entries {
			out[e.Path] = string(e.Kind)
		}
	}
	return out
}

// recordSkillEntries saves the skill entries to the machine state.
func (b *Bed) recordSkillEntries(ctx context.Context, entries map[string]string) error {
	if err := b.writable(); err != nil {
		return err
	}
	unlock, err := b.beginWrite(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	st, err := loadMachine(b.home.Machine())
	if err != nil {
		return err
	}
	st.setSkillEntries(entries)
	return st.save()
}

// newScanState reads the facts, the placed links, and the product folders.
func (b *Bed) newScanState(ctx context.Context, o ScanOptions) (*scanState, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	facts := b.Facts()
	placed, err := harness.LoadPlaced(b.home.Placed())
	if err != nil {
		return nil, err
	}
	s := &scanState{facts: facts, placed: placed, installed: map[harness.ID]bool{},
		userHome: b.env.Home}
	for _, id := range facts.InstalledIDs() {
		s.installed[id] = true
	}
	folders := facts.SkillFolders()
	if o.Project && b.repoPath != "" {
		folders = append(folders, facts.ProjectSkillFolders(filepath.Dir(b.repoPath))...)
	}
	for _, f := range folders {
		s.harnessDirs = append(s.harnessDirs, resolveClean(f.Path))
	}
	for _, l := range b.allLayers() {
		if l.SkillsDir == "" {
			continue
		}
		s.productDirs = append(s.productDirs, productDir{path: resolveClean(l.SkillsDir), label: l.Label})
	}
	return s, nil
}

// scanFolder gives one entry for each child of folder, or one entry for a
// VendorOnly folder.
func (s *scanState) scanFolder(ctx context.Context, folder harness.SkillFolder) ([]namedEntry, error) {
	st, err := os.Stat(folder.Path)
	if err != nil {
		return nil, err
	}
	if folder.VendorOnly {
		e := SkillEntry{Path: folder.Path, Folder: folder.Path, Harnesses: folder.Readers,
			Kind: EntryVendor, ModTime: st.ModTime().UTC()}
		return []namedEntry{{name: filepath.Base(folder.Path), entry: e}}, nil
	}
	children, err := os.ReadDir(folder.Path)
	if err != nil {
		return nil, err
	}
	out := make([]namedEntry, 0, len(children))
	for _, child := range children {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		name := child.Name()
		p := filepath.Join(folder.Path, name)
		e := s.scanChild(folder, name, p)
		out = append(out, namedEntry{name: name, entry: e})
	}
	return out, nil
}

// scanChild reads one child of a harness skill folder. An entry that it
// cannot read is an entry with a note.
func (s *scanState) scanChild(folder harness.SkillFolder, name, p string) SkillEntry {
	e := SkillEntry{Path: p, Folder: folder.Path, Harnesses: slices.Clone(folder.Readers)}
	st, err := os.Lstat(p)
	if err != nil {
		e.Kind = EntryBroken
		e.Note = err.Error()
		return e
	}
	e.ModTime = st.ModTime().UTC()
	if slices.Contains(folder.Vendor, name) {
		e.Kind = EntryVendor
		return e
	}
	if st.Mode()&os.ModeSymlink != 0 {
		return s.scanLink(folder, p, e)
	}
	if !st.IsDir() {
		e.Kind = EntryNotSkill
		return e
	}
	e.Real = absPath(p)
	return s.scanDir(folder, p, e)
}

// scanLink classifies one symlink in a harness skill folder.
func (s *scanState) scanLink(folder harness.SkillFolder, p string, e SkillEntry) SkillEntry {
	raw, err := os.Readlink(p)
	if err != nil {
		e.Kind = EntryBroken
		e.Note = err.Error()
		return e
	}
	e.Target = raw
	_, managed := s.placed.Skill(p)
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		e.Kind = EntryBroken
		if managed {
			e.Kind = EntryManaged
		}
		return e
	}
	e.Real = absPath(real)
	st, err := os.Stat(real)
	if err != nil || !st.IsDir() {
		e.Kind = EntryNotSkill
		if managed {
			e.Kind = EntryManaged
		}
		return e
	}
	if managed {
		e.Kind = EntryManaged
	} else if s.inAnotherHarness(real, folder.Path) {
		e.Kind = EntryLink
	} else if label, ok := s.productLabel(real); ok {
		e.Kind = EntryProduct
		e.Product = label
	} else {
		e.Kind = EntryExternal
	}
	return s.fillContent(e, e.Real, "")
}

// scanDir classifies one folder in a harness skill folder.
func (s *scanState) scanDir(folder harness.SkillFolder, p string, e SkillEntry) SkillEntry {
	data, err := os.ReadFile(filepath.Join(p, "SKILL.md"))
	if err != nil {
		e.Kind = EntryNotSkill
		if !errors.Is(err, fs.ErrNotExist) {
			e.Note = err.Error()
		}
		return e
	}
	text := string(data)
	if target, ok := stubTarget(text); ok {
		e.Kind = EntryStub
		e.Target = target
		real, ok := s.resolveStub(target, p)
		if !ok {
			e.Kind = EntryBroken
			e.Real = ""
			return e
		}
		e.Real = real
		if _, err := os.Stat(filepath.Join(real, "SKILL.md")); err != nil {
			e.Kind = EntryNotSkill
			e.Note = err.Error()
			return e
		}
		return s.fillContent(e, real, "")
	}
	e.Kind = EntryFolder
	e.Real = absPath(p)
	return s.fillContent(e, e.Real, text)
}

// fillContent hashes and reads the front matter of the skill folder dir.
func (s *scanState) fillContent(e SkillEntry, dir, skillMD string) SkillEntry {
	files, bytes, err := skillTreeSize(dir)
	if err != nil {
		e.Note = joinNote(e.Note, err.Error())
		return e
	}
	e.Files, e.Bytes = files, bytes
	if skillMD == "" {
		data, err := os.ReadFile(filepath.Join(dir, "SKILL.md"))
		if err != nil {
			e.Note = joinNote(e.Note, err.Error())
			return e
		}
		skillMD = string(data)
	}
	name, body := splitSkillFront(skillMD)
	e.Name = name
	e.Pointer = pointerName(body)
	if s.entries >= maxScanEntries || s.hashedBytes+bytes > maxScanBytes {
		s.limited = true
		e.Note = joinNote(e.Note, "content hash skipped: scan limit reached")
		return e
	}
	hash, err := SkillHash(os.DirFS(dir))
	if err != nil {
		e.Note = joinNote(e.Note, err.Error())
		return e
	}
	e.Hash = hash
	s.entries++
	s.hashedBytes += bytes
	return e
}

// inAnotherHarness is true when path is inside a harness skill folder
// other than current.
func (s *scanState) inAnotherHarness(path, current string) bool {
	current = resolveClean(current)
	for _, dir := range s.harnessDirs {
		if dir == current {
			continue
		}
		if withinDir(path, dir) {
			return true
		}
	}
	return false
}

// productLabel gives the label of the product layer whose SkillsDir
// holds path.
func (s *scanState) productLabel(path string) (string, bool) {
	for _, d := range s.productDirs {
		if withinDir(path, d.path) {
			return d.label, true
		}
	}
	return "", false
}

// resolveStub resolves the path of a one-line stub to its skill folder.
func (s *scanState) resolveStub(target, folder string) (string, bool) {
	p := target
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		p = filepath.Join(s.userHome, filepath.FromSlash(rest))
	}
	p = filepath.FromSlash(p)
	if !filepath.IsAbs(p) {
		p = filepath.Join(folder, p)
	}
	p = filepath.Clean(p)
	dir := filepath.Dir(p)
	if st, err := os.Stat(p); err == nil && st.IsDir() {
		dir = p
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", false
	}
	st, err := os.Stat(real)
	if err != nil || !st.IsDir() {
		return "", false
	}
	return absPath(real), true
}

// group makes one group for each name and classifies it.
func (s *scanState) group(entries []namedEntry) []SkillGroup {
	byName := map[string][]SkillEntry{}
	for _, e := range entries {
		byName[e.name] = append(byName[e.name], e.entry)
	}
	names := slices.Sorted(maps.Keys(byName))
	out := make([]SkillGroup, 0, len(names))
	for _, name := range names {
		es := byName[name]
		slices.SortFunc(es, func(a, b SkillEntry) int {
			if c := strings.Compare(a.Path, b.Path); c != 0 {
				return c
			}
			return strings.Compare(string(a.Kind), string(b.Kind))
		})
		g := s.makeGroup(name, es)
		if g.Note == "" && s.limited {
			for _, e := range es {
				if strings.Contains(e.Note, "scan limit") {
					g.Note = "some entries were not hashed: scan limit reached"
					break
				}
			}
		}
		out = append(out, g)
	}
	slices.SortFunc(out, func(a, b SkillGroup) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// makeGroup builds one SkillGroup from its entries.
func (s *scanState) makeGroup(name string, entries []SkillEntry) SkillGroup {
	g := SkillGroup{Name: name, Entries: entries, Harnesses: groupHarnesses(entries)}
	g.Hashes = groupHashes(entries)
	g.Twice = s.groupTwice(entries)
	g.Pointer = groupPointer(entries)
	g.Kind = s.groupKind(entries, g.Hashes, g.Harnesses)
	return g
}

// groupKind gives the kind of a group by the rules of the scan.
func (s *scanState) groupKind(entries []SkillEntry, hashes []string, hs []harness.ID) SkillGroupKind {
	kinds := map[SkillEntryKind]bool{}
	for _, e := range entries {
		kinds[e.Kind] = true
	}
	switch {
	case kinds[EntryVendor]:
		return GroupVendor
	case kinds[EntryManaged]:
		return GroupManaged
	case kinds[EntryBroken]:
		return GroupBroken
	case kinds[EntryProduct]:
		return GroupProduct
	case kinds[EntryNotSkill]:
		return GroupNotSkill
	case len(hashes) >= 2:
		return GroupConflict
	case len(hs) <= 1:
		return GroupOneHarness
	}
	return GroupSame
}

// groupHarnesses gives the installed harnesses that see the name.
func groupHarnesses(entries []SkillEntry) []harness.ID {
	seen := map[harness.ID]bool{}
	for _, e := range entries {
		for _, id := range e.Harnesses {
			seen[id] = true
		}
	}
	ids := harness.IDs()
	out := []harness.ID{}
	for _, id := range ids {
		if seen[id] {
			out = append(out, id)
		}
	}
	return out
}

// groupHashes gives the unique content hashes of the group, sorted.
func groupHashes(entries []SkillEntry) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, e := range entries {
		if e.Hash != "" && !seen[e.Hash] {
			seen[e.Hash] = true
			out = append(out, e.Hash)
		}
	}
	slices.Sort(out)
	return out
}

// groupTwice gives the harnesses that see the name in two folders and do
// not dedup it.
func (s *scanState) groupTwice(entries []SkillEntry) []harness.ID {
	folders := map[harness.ID]map[string]bool{}
	for _, e := range entries {
		for _, id := range e.Harnesses {
			if folders[id] == nil {
				folders[id] = map[string]bool{}
			}
			folders[id][e.Folder] = true
		}
	}
	out := []harness.ID{}
	for _, id := range harness.IDs() {
		if len(folders[id]) > 1 && !s.facts.Dedups(id) {
			out = append(out, id)
		}
	}
	return out
}

// groupPointer gives the CLI name of a pointer skill in the group.
func groupPointer(entries []SkillEntry) string {
	seen := map[string]bool{}
	name := ""
	for _, e := range entries {
		if e.Pointer != "" && !seen[e.Pointer] {
			seen[e.Pointer] = true
			name = e.Pointer
		}
	}
	if len(seen) == 1 {
		return name
	}
	return ""
}

// installedReaders filters readers to the installed harnesses.
func installedReaders(readers []harness.ID, installed map[harness.ID]bool) []harness.ID {
	out := make([]harness.ID, 0, len(readers))
	for _, id := range harness.IDs() {
		if installed[id] && slices.Contains(readers, id) {
			out = append(out, id)
		}
	}
	return out
}

// stubTarget gives the target path when text after trim is one line @path.
func stubTarget(text string) (string, bool) {
	t := strings.TrimSpace(text)
	if t == "" || strings.Contains(t, "\n") {
		return "", false
	}
	p, ok := strings.CutPrefix(t, "@")
	if !ok {
		return "", false
	}
	p = strings.TrimSpace(p)
	if p == "" {
		return "", false
	}
	return p, true
}

// splitSkillFront splits the name and the body of a SKILL.md text.
func splitSkillFront(text string) (string, string) {
	text = strings.TrimPrefix(text, "\ufeff")
	if !strings.HasPrefix(text, "---\n") && !strings.HasPrefix(text, "---\r\n") {
		return "", text
	}
	rest := text[strings.Index(text, "\n")+1:]
	if i := strings.Index(rest, "\n---"); i >= 0 {
		head := rest[:i]
		after := rest[i+1:]
		if j := strings.Index(after, "\n"); j >= 0 {
			body := after[j+1:]
			var fm struct {
				Name string `yaml:"name"`
			}
			if err := yaml.Unmarshal([]byte(head), &fm); err == nil {
				return strings.TrimSpace(fm.Name), body
			}
			return frontNameLine(head), body
		}
	}
	return "", text
}

// frontNameLine reads a flat name line of a front matter.
func frontNameLine(head string) string {
	for _, line := range strings.Split(head, "\n") {
		if k, v, ok := strings.Cut(line, ":"); ok && strings.TrimSpace(k) == "name" {
			return strings.Trim(strings.TrimSpace(v), `"'`)
		}
	}
	return ""
}

// pointerName gives the one CLI name of a pointer table in body.
func pointerName(body string) string {
	seen := map[string]bool{}
	for _, line := range strings.Split(body, "\n") {
		t := strings.TrimSpace(line)
		if !strings.HasPrefix(t, "|") {
			continue
		}
		for _, cli := range tableCLIs(t) {
			seen[cli] = true
		}
	}
	if len(seen) != 1 {
		return ""
	}
	for cli := range seen {
		return cli
	}
	return ""
}

// tableCLIs gives the CLI names of "<cli> skills <topic>" cells in one
// table line.
func tableCLIs(line string) []string {
	var out []string
	spans := pointerLine.FindAllStringSubmatch(line, -1)
	if len(spans) > 0 {
		for _, m := range spans {
			if cli := skillCLI(strings.Fields(m[1])); cli != "" {
				out = append(out, cli)
			}
		}
		return out
	}
	for _, cell := range strings.Split(line, "|") {
		if cli := skillCLI(strings.Fields(cell)); cli != "" {
			out = append(out, cli)
		}
	}
	return out
}

// skillCLI gives the CLI of tokens "<cli> skills <topic>".
func skillCLI(tokens []string) string {
	if len(tokens) < 3 || tokens[1] != "skills" || strings.HasPrefix(tokens[2], "-") {
		return ""
	}
	return tokens[0]
}

// skillTreeSize counts the files and bytes that SkillHash reads.
func skillTreeSize(dir string) (int, int64, error) {
	files := 0
	var bytes int64
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == dir {
			return nil
		}
		if d.IsDir() && d.Name() == ".git" {
			return fs.SkipDir
		}
		if d.Name() == ".DS_Store" {
			return nil
		}
		if d.Type().IsRegular() {
			info, err := d.Info()
			if err != nil {
				return err
			}
			files++
			bytes += info.Size()
		}
		return nil
	})
	return files, bytes, err
}

// resolveClean gives the absolute path of p with links resolved.
func resolveClean(p string) string {
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return absPath(real)
	}
	return absPath(p)
}

// withinDir is true when path is dir or below it.
func withinDir(path, dir string) bool {
	rel, err := filepath.Rel(filepath.Clean(dir), filepath.Clean(path))
	if err != nil || filepath.IsAbs(rel) {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// joinNote adds text to a note once.
func joinNote(note, text string) string {
	if note == "" {
		return text
	}
	if strings.Contains(note, text) {
		return note
	}
	return note + "; " + text
}
