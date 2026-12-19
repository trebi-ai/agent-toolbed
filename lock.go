package toolbed

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Platform is an os and an arch, for example darwin-arm64.
type Platform string

// Source says where any machine gets the exact version of a tool, for
// example github:slingdata-io/sling-cli or cargo:rbw@0.5.0. "system" means
// that only a system manager has it.
type Source string

// Asset is the download of one platform.
type Asset struct {
	URL    string `yaml:"url" json:"url"`
	SHA256 string `yaml:"sha256" json:"sha256"`
}

// LockEntry is the locked version of one tool. It holds no local path and
// not the manager that installed the tool on this machine.
type LockEntry struct {
	Version string               `yaml:"version,omitempty" json:"version,omitempty"`
	Source  Source               `yaml:"source,omitempty" json:"source,omitempty"`
	Bins    []string             `yaml:"bins,omitempty,flow" json:"bins,omitempty"`
	Assets  map[Platform]Asset   `yaml:"assets,omitempty" json:"assets,omitempty"`
	System  map[string]string    `yaml:"system,omitempty,flow" json:"system,omitempty"`
	Skills  map[string]LockSkill `yaml:"skills,omitempty" json:"skills,omitempty"`
	MCP     *MCPSpec             `yaml:"mcp,omitempty" json:"mcp,omitempty"`
}

// Lock is toolbed.lock. The tool writes it, sorted, with no comments.
// WrittenBy is the program and the version of the last build that saved it,
// for example "toolbed 0.1.0".
type Lock struct {
	Version      int                  `yaml:"version"`
	WrittenBy    string               `yaml:"written_by,omitempty"`
	Tools        map[string]LockEntry `yaml:"tools"`
	Instructions *LockSkill           `yaml:"instructions,omitempty"`
	path         string
	// build is the version of this build. Save writes it to WrittenBy
	// when it is known.
	build string
}

// LockMerge is what MergeLock adds to the lock. Differs are the tools with
// another version here; their entries stay as they are.
type LockMerge struct {
	Added   []LockChange `json:"added,omitempty"`
	Differs []LockDiff   `json:"differs,omitempty"`
}

// LockDiff is a tool that has one version here and another in a lock text.
type LockDiff struct {
	Tool  string `json:"tool"`
	Here  string `json:"here"`
	Other string `json:"other"`
}

const (
	DarwinARM64  Platform = "darwin-arm64"
	DarwinAMD64  Platform = "darwin-amd64"
	LinuxAMD64   Platform = "linux-amd64"
	LinuxARM64   Platform = "linux-arm64"
	WindowsAMD64 Platform = "windows-amd64"
	WindowsARM64 Platform = "windows-arm64"
)

const sourceSystem Source = "system"

// writtenByName starts the written_by line of the lock.
const writtenByName = "toolbed"

var (
	sha256Hex = regexp.MustCompile(`^[0-9a-f]{64}$`)
	skillHex  = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	commitHex = regexp.MustCompile(`^[0-9a-f]{40}$`)
	repoName  = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
)

// Platforms gives all platforms.
func Platforms() []Platform {
	return []Platform{DarwinARM64, DarwinAMD64, LinuxAMD64, LinuxARM64, WindowsAMD64, WindowsARM64}
}

// CurrentPlatform is the platform of this build.
func CurrentPlatform() Platform { return Platform(runtime.GOOS + "-" + runtime.GOARCH) }

// OS gives the os part, for example darwin.
func (p Platform) OS() string {
	goos, _, _ := strings.Cut(string(p), "-")
	return goos
}

// Fallback gives the platform whose build runs on p under emulation:
// windows-arm64 runs windows-amd64 builds. Other platforms have none.
func (p Platform) Fallback() (Platform, bool) {
	if p == WindowsARM64 {
		return WindowsAMD64, true
	}
	return "", false
}

func ParsePlatform(s string) (Platform, error) {
	for _, p := range Platforms() {
		if string(p) == s {
			return p, nil
		}
	}
	return "", fmt.Errorf("%w: platform %q", ErrInvalid, s)
}

// ParseSource accepts github:<owner>/<repo>, aqua:<owner>/<repo>,
// go:<module>, cargo:<crate>, npm:<package>, pypi:<package>, each with an
// optional @<version>, conda:<name>, and system.
func ParseSource(s string) (Source, error) {
	if s == string(sourceSystem) {
		return sourceSystem, nil
	}
	src := Source(s)
	backend, rest, ok := strings.Cut(s, ":")
	if !ok {
		return "", fmt.Errorf("%w: source %q: use <backend>:<name> or system", ErrInvalid, s)
	}
	name := src.Name()
	switch {
	case !src.UserSpace():
		return "", fmt.Errorf("%w: source %q: unknown backend %q", ErrInvalid, s, backend)
	case name == "" || strings.ContainsAny(rest, " \t"):
		return "", fmt.Errorf("%w: source %q: no name", ErrInvalid, s)
	case (backend == "github" || backend == "aqua") && !repoName.MatchString(name):
		return "", fmt.Errorf("%w: source %q: use %s:<owner>/<repo>", ErrInvalid, s, backend)
	case backend == "conda" && src.Version() != "":
		return "", fmt.Errorf("%w: source %q: conda takes no version", ErrInvalid, s)
	case strings.HasSuffix(rest, "@"):
		return "", fmt.Errorf("%w: source %q: empty version", ErrInvalid, s)
	}
	return src, nil
}

// Backend gives github, aqua, go, cargo, npm, pypi, conda or system.
func (s Source) Backend() string {
	if s == sourceSystem {
		return string(sourceSystem)
	}
	b, _, _ := strings.Cut(string(s), ":")
	return b
}

// Name gives the package with no backend and no version.
func (s Source) Name() string {
	_, rest, ok := strings.Cut(string(s), ":")
	if !ok {
		return ""
	}
	// A scoped npm package starts with @.
	if i := strings.LastIndex(rest, "@"); i > 0 {
		return rest[:i]
	}
	return rest
}

// Version gives the version after @, or empty.
func (s Source) Version() string {
	_, rest, _ := strings.Cut(string(s), ":")
	if i := strings.LastIndex(rest, "@"); i > 0 {
		return rest[i+1:]
	}
	return ""
}

func (s Source) System() bool { return s == sourceSystem }

// UserSpace is true for a backend that installs with no root.
func (s Source) UserSpace() bool {
	switch s.Backend() {
	case "github", "aqua", "go", "cargo", "npm", "pypi", "conda":
		return true
	}
	return false
}

// binary is true for a source that gives one build per platform, so an
// install needs the asset of the platform.
func (s Source) binary() bool {
	switch s.Backend() {
	case "github", "aqua":
		return true
	}
	return false
}

// MarshalYAML writes an asset on one line.
func (a Asset) MarshalYAML() (any, error) {
	return &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Style: yaml.FlowStyle, Content: []*yaml.Node{
		scalar("url"), scalar(a.URL), scalar("sha256"), scalar(a.SHA256),
	}}, nil
}

// LoadLock reads a lock file. A missing file gives an empty lock.
func LoadLock(path string) (*Lock, error) {
	l := &Lock{Version: 1, Tools: map[string]LockEntry{}, path: path}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return l, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	if err := l.decode(data, path); err != nil {
		return nil, err
	}
	return l, nil
}

// LockText gives the text of a lock file with only the entries of tools.
// A tool with no entry is left out.
func (b *Bed) LockText(tools []string) ([]byte, error) {
	l := &Lock{Version: 1, Tools: map[string]LockEntry{}, path: b.lock.path}
	for _, t := range tools {
		if e, ok := b.lock.Entry(t); ok {
			l.Set(t, e)
		}
	}
	return l.Bytes()
}

// MergeLock adds each entry of a lock text that this lock does not have.
// It never changes an entry that is here: a different version goes to
// Differs. With DryRun it writes nothing.
func (b *Bed) MergeLock(ctx context.Context, text []byte) (LockMerge, error) {
	return b.mergeLock(ctx, text, b.dryRun)
}

// mergeLock is MergeLock with its own dry flag.
func (b *Bed) mergeLock(ctx context.Context, text []byte, dry bool) (LockMerge, error) {
	var m LockMerge
	if len(bytes.TrimSpace(text)) == 0 {
		return m, nil
	}
	other := &Lock{}
	if err := other.decode(text, "the other lock"); err != nil {
		return m, err
	}
	if !dry {
		unlock, err := b.beginWrite(ctx)
		if err != nil {
			return m, err
		}
		defer unlock()
	}
	names := make([]string, 0, len(other.Tools))
	for n := range other.Tools {
		names = append(names, n)
	}
	slices.Sort(names)
	for _, n := range names {
		e := other.Tools[n]
		here, ok := b.lock.Entry(n)
		switch {
		case !ok:
			b.lock.Set(n, e)
			m.Added = append(m.Added, LockChange{Tool: n, To: e.Version, Source: e.Source})
		case here.Version != e.Version:
			m.Differs = append(m.Differs, LockDiff{Tool: n, Here: here.Version, Other: e.Version})
		}
	}
	if dry || len(m.Added) == 0 {
		return m, nil
	}
	return m, b.lock.Save()
}

func (l *Lock) Path() string { return l.path }

func (l *Lock) Entry(name string) (LockEntry, bool) {
	e, ok := l.Tools[name]
	return e, ok
}

func (l *Lock) Set(name string, e LockEntry) { l.Tools[name] = e }

// Delete removes the entry. It gives false when it is not there.
func (l *Lock) Delete(name string) bool {
	_, ok := l.Tools[name]
	delete(l.Tools, name)
	return ok
}

// Bytes gives the file text: sorted keys, so two machines that hold the same
// lock get the same bytes.
func (l *Lock) Bytes() ([]byte, error) {
	var b bytes.Buffer
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	if err := enc.Encode(l); err != nil {
		return nil, fmt.Errorf("encode %s: %w", l.path, err)
	}
	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("encode %s: %w", l.path, err)
	}
	return b.Bytes(), nil
}

// Save writes the lock when its bytes change.
func (l *Lock) Save() error {
	if l.build != "" {
		l.WrittenBy = writtenByName + " " + l.build
	}
	data, err := l.Bytes()
	if err != nil {
		return err
	}
	return writeFile(l.path, data)
}

// decode reads the lock text data of the file name and checks it.
func (l *Lock) decode(data []byte, name string) error {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(l); err != nil {
		return fmt.Errorf("%w: %s: %w", ErrInvalid, name, err)
	}
	if l.Tools == nil {
		l.Tools = map[string]LockEntry{}
	}
	if err := l.validate(); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

func (l *Lock) validate() error {
	if l.Version != 1 {
		return fmt.Errorf("%w: version %d: this build reads version 1", ErrInvalid, l.Version)
	}
	for name, e := range l.Tools {
		if err := checkName(name); err != nil {
			return err
		}
		if err := e.validate(); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	if l.Instructions != nil {
		if err := l.Instructions.validate("instructions"); err != nil {
			return err
		}
	}
	return nil
}

func (e LockEntry) validate() error {
	if e.Version == "" && len(e.Skills) == 0 && e.MCP == nil {
		return fmt.Errorf("%w: an entry needs a version, skills, or mcp", ErrInvalid)
	}
	if e.MCP != nil {
		if err := e.MCP.validate(); err != nil {
			return err
		}
	}
	if e.Source != "" {
		if _, err := ParseSource(string(e.Source)); err != nil {
			return err
		}
	}
	for p, a := range e.Assets {
		if _, err := ParsePlatform(string(p)); err != nil {
			return err
		}
		if !sha256Hex.MatchString(a.SHA256) {
			return fmt.Errorf("%w: %s: sha256 must be 64 hex characters", ErrInvalid, p)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(e.Skills)) {
		if err := e.Skills[name].validate("skill " + name); err != nil {
			return err
		}
	}
	return nil
}

// validate checks the hash and the commit of one locked content. Name is
// for the error.
func (l LockSkill) validate(name string) error {
	if !skillHex.MatchString(l.SHA256) {
		return fmt.Errorf("%w: %s: sha256 must be sha256: and 64 hex characters", ErrInvalid, name)
	}
	if l.Commit != "" && !commitHex.MatchString(l.Commit) {
		return fmt.Errorf("%w: %s: commit must be 40 hex characters", ErrInvalid, name)
	}
	return nil
}
