// Package manager reads the package managers of a machine through YAML
// manager files: which managers are present, what they installed, and which
// manager owns a file.
package manager

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Kind is the kind of a manager.
type Kind string

// Format is the format of the output of a list or owner command.
type Format string

// Probe reads a version from a file with no command.
type Probe string

// Detect tells if a manager is on this machine: a command that exits 0, or
// a file that exists. In YAML it is a command, or a mapping {file: path}.
type Detect struct {
	Cmd  string
	File string
}

// PinsVersion tells if the install command installs the version that it
// names: true, false, or partial (only some packages can).
type PinsVersion string

// Var is a value that a manager file uses in its templates: the output of
// a command, else an env var, else a default.
type Var struct {
	Cmd     string `yaml:"cmd"`
	Env     string `yaml:"env"`
	Default string `yaml:"default"`
}

// Parse reads the output of a command.
//
// json: Items is a dot path to the list or the map of packages. Name,
// Version and Path are dot paths in one item; "@key" is the map key.
// regex: Pattern has the groups name and version. Bin matches a line under
// a package that names one command (group bin).
// table: Name and Version are column titles.
// dirs: Pattern matches each path, with the groups name and version.
type Parse struct {
	Format  Format `yaml:"format"`
	Items   string `yaml:"items"`
	Name    string `yaml:"name"`
	Version string `yaml:"version"`
	Path    string `yaml:"path"`
	Pattern string `yaml:"pattern"`
	Bin     string `yaml:"bin"`
	// URLs are dot paths to the URLs of a package (json only), for
	// example its source archive. A GitHub URL gives a source.
	URLs []string `yaml:"urls"`
}

// Owner finds the package of a path: path templates first, else a command.
type Owner struct {
	Path  []string `yaml:"path"`
	Cmd   string   `yaml:"cmd"`
	Parse Parse    `yaml:"parse"`
}

// List lists the packages: a command, or the paths of a glob (Dirs). File
// is a file that the command writes; the parse reads it in place of
// stdout. With the format scoop-apps, Dirs is the one folder to read.
type List struct {
	Cmd   string `yaml:"cmd"`
	File  string `yaml:"file"`
	Dirs  string `yaml:"dirs"`
	Parse Parse  `yaml:"parse"`
}

// Search finds one package that the manager can install. A file can give
// only the command: then exit 0 with output means "found".
type Search struct {
	Cmd   string `yaml:"cmd"`
	Parse Parse  `yaml:"parse"`
}

// Bins finds the commands of a package: a glob (Path) or the lines of a
// command (Cmd). Filter keeps a line, or the real path of a file, that holds
// the text.
type Bins struct {
	Path   string `yaml:"path"`
	Cmd    string `yaml:"cmd"`
	Filter string `yaml:"filter"`
}

// File is one manager file.
type File struct {
	Name        string         `yaml:"name"`
	Label       string         `yaml:"label"`
	Platforms   []string       `yaml:"platforms"`
	Kind        Kind           `yaml:"kind"`
	Detect      Detect         `yaml:"detect"`
	Vars        map[string]Var `yaml:"vars"`
	Owner       Owner          `yaml:"owner"`
	List        List           `yaml:"list"`
	Bins        Bins           `yaml:"bins"`
	Probe       Probe          `yaml:"probe"`
	Source      string         `yaml:"source"`
	Search      Search         `yaml:"search"`
	Install     string         `yaml:"install"`
	Upgrade     string         `yaml:"upgrade"`
	Uninstall   string         `yaml:"uninstall"`
	PinsVersion PinsVersion    `yaml:"pins_version"`
	NeedsRoot   bool           `yaml:"needs_root"`
}

// template is a text with placeholders such as {name}. Only lower case names
// are placeholders, so ${Package} and %{NAME} stay as they are.
type template string

const (
	KindSystem   Kind = "system"
	KindLanguage Kind = "language"
	KindVersion  Kind = "version"
)

const (
	FormatJSON  Format = "json"
	FormatRegex Format = "regex"
	FormatTable Format = "table"
	FormatDirs  Format = "dirs"
	// FormatWingetExport reads the JSON file of winget export.
	FormatWingetExport Format = "winget-export"
	// FormatScoopApps reads <dir>/<name>/current/manifest.json.
	FormatScoopApps Format = "scoop-apps"
	// FormatPipe reads name|version lines.
	FormatPipe Format = "pipe"
)

const (
	PinsTrue    PinsVersion = "true"
	PinsFalse   PinsVersion = "false"
	PinsPartial PinsVersion = "partial"
)

const ProbeGoBuildInfo Probe = "go-buildinfo"

var (
	ErrInvalid = errors.New("manager: invalid")

	placeholder = regexp.MustCompile(`\{([a-z][a-z0-9_]*)\}`)
	varName     = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
)

// ParseFile decodes a manager file with known fields only and checks it.
func ParseFile(data []byte) (File, error) {
	var f File
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&f); err != nil {
		return File{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if f.Name == "harnesses" {
		return File{}, fmt.Errorf("%w: %s: name %q is reserved", ErrInvalid, f.Name, f.Name)
	}
	if err := f.check(); err != nil {
		return File{}, fmt.Errorf("%w: %s: %w", ErrInvalid, f.Name, err)
	}
	return f, nil
}

// UnmarshalYAML takes a command, or a mapping with cmd and parse.
func (s *Search) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		*s = Search{Cmd: n.Value}
		return nil
	}
	type plain Search
	var p plain
	if err := decodeKnown(n, &p); err != nil {
		return err
	}
	*s = Search(p)
	return nil
}

// UnmarshalYAML takes a command, or a mapping {file: path}.
func (d *Detect) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		*d = Detect{Cmd: n.Value}
		return nil
	}
	var m struct {
		File string `yaml:"file"`
	}
	if err := decodeKnown(n, &m); err != nil {
		return err
	}
	*d = Detect{File: m.File}
	return nil
}

// UnmarshalYAML takes true, false or partial.
func (p *PinsVersion) UnmarshalYAML(n *yaml.Node) error {
	v := PinsVersion(strings.ToLower(n.Value))
	if n.Kind != yaml.ScalarNode || !slices.Contains([]PinsVersion{PinsTrue, PinsFalse, PinsPartial}, v) {
		return fmt.Errorf("line %d: pins_version: use true, false or partial", n.Line)
	}
	*p = v
	return nil
}

// DisplayName is the label, else the name.
func (f File) DisplayName() string {
	if f.Label != "" {
		return f.Label
	}
	return f.Name
}

func (f File) check() error {
	if !varName.MatchString(strings.ReplaceAll(f.Name, "-", "_")) {
		return fmt.Errorf("name %q", f.Name)
	}
	if len(f.Platforms) == 0 || (f.Detect.Cmd == "") == (f.Detect.File == "") {
		return errors.New("platforms and detect (a command or {file: path}) are required")
	}
	if !slices.Contains([]Kind{KindSystem, KindLanguage, KindVersion}, f.Kind) {
		return fmt.Errorf("kind %q: use system, language or version", f.Kind)
	}
	if f.Probe != "" && f.Probe != ProbeGoBuildInfo {
		return fmt.Errorf("probe %q", f.Probe)
	}
	for _, p := range []Parse{f.Owner.Parse, f.List.Parse, f.Search.Parse} {
		if err := p.check(); err != nil {
			return err
		}
	}
	known := []string{"name", "version", "path", "home", "hash"}
	for n := range f.Vars {
		if !varName.MatchString(n) || slices.Contains(known, n) {
			return fmt.Errorf("vars: bad name %q", n)
		}
		known = append(known, n)
	}
	for key, t := range f.templates() {
		for _, p := range template(t).placeholders() {
			if !slices.Contains(known, p) {
				return fmt.Errorf("%s: unknown placeholder {%s}", key, p)
			}
		}
	}
	return nil
}

// templates gives each template of the file by its key.
func (f File) templates() map[string]string {
	t := map[string]string{
		"detect": f.Detect.Cmd, "detect.file": f.Detect.File, "owner.cmd": f.Owner.Cmd, "list.cmd": f.List.Cmd,
		"list.file": f.List.File, "list.dirs": f.List.Dirs,
		"bins.path": f.Bins.Path, "bins.cmd": f.Bins.Cmd, "bins.filter": f.Bins.Filter, "source": f.Source,
		"search.cmd": f.Search.Cmd, "install": f.Install, "upgrade": f.Upgrade, "uninstall": f.Uninstall,
	}
	for i, p := range f.Owner.Path {
		t[fmt.Sprintf("owner.path[%d]", i)] = p
	}
	for n, v := range f.Vars {
		t["vars."+n+".cmd"] = v.Cmd
		t["vars."+n+".default"] = v.Default
	}
	return t
}

// on is true when the file is for goos.
func (f File) on(goos string) bool { return slices.Contains(f.Platforms, goos) }

func (p Parse) check() error {
	switch p.Format {
	case "", FormatJSON, FormatTable, FormatWingetExport, FormatScoopApps, FormatPipe:
	case FormatRegex, FormatDirs:
		if p.Pattern == "" {
			return fmt.Errorf("parse %s needs a pattern", p.Format)
		}
	default:
		return fmt.Errorf("parse: format %q", p.Format)
	}
	for _, re := range []string{p.Pattern, p.Bin} {
		if _, err := regexp.Compile(re); err != nil {
			return fmt.Errorf("parse: %w", err)
		}
	}
	return nil
}

func (t template) placeholders() []string {
	var out []string
	for _, m := range placeholder.FindAllStringSubmatch(string(t), -1) {
		out = append(out, m[1])
	}
	return out
}

// expand fills the placeholders. "~/" at the start is {home}/. A
// placeholder with no value or an empty value is an error.
func (t template) expand(vals map[string]string) (string, error) {
	s := string(t)
	if strings.HasPrefix(s, "~/") {
		s = "{home}" + s[1:]
	}
	var missing string
	out := placeholder.ReplaceAllStringFunc(s, func(m string) string {
		n := m[1 : len(m)-1]
		v, ok := vals[n]
		if (!ok || v == "") && missing == "" {
			missing = n
		}
		return v
	})
	if missing != "" {
		return "", fmt.Errorf("%w: %q: no value for {%s}", ErrInvalid, t, missing)
	}
	return out, nil
}

// argv splits the template into words, then fills the placeholders of each
// word, so a value with a space stays one word. Single and double quotes
// group words.
func (t template) argv(vals map[string]string) ([]string, error) {
	words, err := splitWords(string(t))
	if err != nil {
		return nil, err
	}
	if len(words) == 0 {
		return nil, fmt.Errorf("%w: empty command", ErrInvalid)
	}
	for i, w := range words {
		if words[i], err = template(w).expand(vals); err != nil {
			return nil, err
		}
	}
	return words, nil
}

// pattern makes a path template a regexp. The placeholders that vals does
// not fill become the groups name, version and hash. A * matches a part of
// one path segment. A template that ends with "/" matches the start of a
// path. With fold, case does not count, as in Windows paths.
func (t template) pattern(vals map[string]string, fold bool) (*regexp.Regexp, error) {
	s := string(t)
	if strings.HasPrefix(s, "~/") {
		s = "{home}" + s[1:]
	}
	var b strings.Builder
	if fold {
		b.WriteString("(?i)")
	}
	b.WriteString("^")
	last := 0
	// A * in the text matches a part of one path segment.
	lit := func(t string) string { return strings.ReplaceAll(regexp.QuoteMeta(toSlash(t)), `\*`, `[^/]*`) }
	for _, m := range placeholder.FindAllStringSubmatchIndex(s, -1) {
		b.WriteString(lit(s[last:m[0]]))
		n := s[m[2]:m[3]]
		if v, ok := vals[n]; ok {
			b.WriteString(regexp.QuoteMeta(toSlash(strings.TrimSuffix(v, "/"))))
		} else {
			b.WriteString(group(n, m[0] > 0 && s[m[0]-1] == '-'))
		}
		last = m[1]
	}
	b.WriteString(lit(s[last:]))
	if !strings.HasSuffix(s, "/") {
		b.WriteString("$")
	}
	re, err := regexp.Compile(b.String())
	if err != nil {
		return nil, fmt.Errorf("%w: %q: %w", ErrInvalid, t, err)
	}
	return re, nil
}

// group is the regexp of a placeholder in a path. A version after "-"
// starts with a digit, so "git-lfs-3.0" gives git-lfs and 3.0.
func group(name string, afterDash bool) string {
	switch name {
	case "name":
		return `(?P<name>(?:@[^/]+/)?[^/]+?)`
	case "version":
		if afterDash {
			return `(?P<version>[0-9][^/]*)`
		}
		return `(?P<version>[^/]+)`
	case "hash":
		return `(?P<hash>[0-9a-z]+)`
	}
	return `[^/]+`
}

// splitWords splits a command line into words. It knows single and double
// quotes and no other shell syntax.
func splitWords(s string) ([]string, error) {
	var words []string
	var cur strings.Builder
	in, quote := false, rune(0)
	for _, r := range s {
		switch {
		case quote != 0 && r == quote:
			quote = 0
		case quote != 0:
			cur.WriteRune(r)
		case r == '\'' || r == '"':
			quote, in = r, true
		case r == ' ' || r == '\t' || r == '\n':
			if in {
				words = append(words, cur.String())
				cur.Reset()
				in = false
			}
		default:
			cur.WriteRune(r)
			in = true
		}
	}
	if quote != 0 {
		return nil, fmt.Errorf("%w: %q: a quote is not closed", ErrInvalid, s)
	}
	if in {
		words = append(words, cur.String())
	}
	return words, nil
}

func toSlash(p string) string { return strings.ReplaceAll(p, `\`, "/") }

// decodeKnown decodes a node into v and refuses an unknown key.
func decodeKnown(n *yaml.Node, v any) error {
	b, err := yaml.Marshal(n)
	if err != nil {
		return err
	}
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	return dec.Decode(v)
}
