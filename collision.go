package toolbed

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	toml "github.com/pelletier/go-toml/v2"

	"github.com/trebi-ai/agent-toolbed/manager"
)

// CollisionKind names a kind of collision.
type CollisionKind string

// Collision is a conflict that the user must know about. No fix changes
// it: the user chooses.
type Collision struct {
	Kind       CollisionKind     `json:"kind"`
	Tool       string            `json:"tool,omitempty"`
	Command    string            `json:"command,omitempty"`
	Copies     []manager.Package `json:"copies,omitempty"`
	PinFile    string            `json:"pin_file,omitempty"`
	PinVersion string            `json:"pin_version,omitempty"`
	Tools      []string          `json:"tools,omitempty"`
	Note       string            `json:"note"`
}

// folderPin is the version of a runtime that a file in a folder sets.
type folderPin struct {
	File    string
	Version string
}

const (
	// CollisionTwoCopies is two copies of a declared command on PATH.
	CollisionTwoCopies CollisionKind = "two_copies"
	// CollisionFolderPin is a folder pin of a runtime that differs from
	// the lock. The folder pin wins.
	CollisionFolderPin CollisionKind = "folder_pin"
	// CollisionOneCommand is two declared tools that give one command.
	CollisionOneCommand CollisionKind = "one_command"
	// CollisionBuildDiffers is two copies of one version whose --version
	// output differs.
	CollisionBuildDiffers CollisionKind = "build_differs"
)

// buildTimeout limits each --version call.
const buildTimeout = 2 * time.Second

// Collisions finds the collisions of the declared tools: two copies on
// PATH, two builds of one version, a folder pin in dir or above it (empty
// is the work folder), and two tools that give one command. It runs
// --version of a copy only for two copies of one version.
func (b *Bed) Collisions(ctx context.Context, dir string) ([]Collision, error) {
	if dir == "" {
		dir = b.workDir
	}
	ms, err := b.managers(ctx)
	if err != nil {
		return nil, err
	}
	var out []Collision
	for _, d := range b.Set().Tools() {
		cs, err := b.copyCollisions(ctx, ms, d)
		if err != nil {
			return nil, err
		}
		out = append(out, cs...)
	}
	out = append(out, b.pinCollisions(dir)...)
	return append(out, b.commandCollisions()...), nil
}

// copyCollisions gives the two copies and the build collisions of one
// tool.
func (b *Bed) copyCollisions(ctx context.Context, ms []*manager.Manager, d Declared) ([]Collision, error) {
	var out []Collision
	for i, c := range b.binCommands(d) {
		copies, err := b.copiesOf(ctx, ms, c)
		if err != nil {
			return nil, err
		}
		if len(copies) > 1 {
			first := copies[0]
			out = append(out, Collision{Kind: CollisionTwoCopies, Tool: d.Name, Command: c, Copies: copies,
				Note: fmt.Sprintf("the first copy wins: %s (%s)", b.tilde(first.Path), b.copyLabel(first))})
		}
		if i > 0 {
			continue
		}
		if t := b.miseLink([]string{c}); t != "" && !slices.ContainsFunc(copies, func(p manager.Package) bool { return sameFile(p.Path, t) }) {
			e, _ := b.lock.Entry(d.Name)
			copies = append(copies, manager.Package{Manager: "mise", Name: d.Name, Version: e.Version, Path: t})
		}
		if bc, ok := b.buildCollision(ctx, d.Name, c, copies); ok {
			out = append(out, bc)
		}
	}
	return out, nil
}

// copiesOf gives each copy of a command on PATH with its owner. Two
// entries of PATH that reach one file count once.
func (b *Bed) copiesOf(ctx context.Context, ms []*manager.Manager, command string) ([]manager.Package, error) {
	var out []manager.Package
	for _, p := range b.env.FindAll(command, b.home.Bin()) {
		if slices.ContainsFunc(out, func(o manager.Package) bool { return sameFile(o.Path, p) }) {
			continue
		}
		pk, err := b.owner(ctx, ms, p)
		if err != nil {
			return nil, err
		}
		pk.Path = p
		out = append(out, pk)
	}
	return out, nil
}

// buildCollision runs --version of two copies of one version and gives a
// collision when the outputs differ.
func (b *Bed) buildCollision(ctx context.Context, tool, command string, copies []manager.Package) (Collision, bool) {
	for i, x := range copies {
		for _, y := range copies[i+1:] {
			if x.Version == "" || x.Version != y.Version {
				continue
			}
			ox, okx := b.versionOutput(ctx, x.Path)
			oy, oky := b.versionOutput(ctx, y.Path)
			if !okx || !oky || ox == oy {
				continue
			}
			return Collision{Kind: CollisionBuildDiffers, Tool: tool, Command: command, Copies: []manager.Package{x, y},
				Note: fmt.Sprintf("two builds of %s %s give a different --version: %s (%s) and %s (%s)",
					tool, x.Version, b.tilde(x.Path), b.copyLabel(x), b.tilde(y.Path), b.copyLabel(y))}, true
		}
	}
	return Collision{}, false
}

// versionOutput runs "<path> --version" with a timeout of 2 s.
func (b *Bed) versionOutput(ctx context.Context, path string) (string, bool) {
	ctx, cancel := context.WithTimeout(ctx, buildTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "--version")
	cmd.Env = append(os.Environ(), "PATH="+strings.Join(b.env.Path, string(os.PathListSeparator)))
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if (err != nil && !errors.As(err, &exit)) || ctx.Err() != nil {
		return "", false
	}
	return strings.TrimSpace(string(out)), true
}

// pinCollisions gives a collision for each folder pin of a declared
// runtime that differs from the lock.
func (b *Bed) pinCollisions(dir string) []Collision {
	pins := b.folderPins(dir)
	var out []Collision
	for _, d := range b.Set().Tools() {
		p, ok := pins[d.Name]
		e, locked := b.lock.Entry(d.Name)
		if !ok || !locked || e.Version == "" || pinAccepts(b.matchOf(d.Name), e.Version, p.Version) {
			continue
		}
		out = append(out, Collision{Kind: CollisionFolderPin, Tool: d.Name, PinFile: p.File, PinVersion: p.Version,
			Note: fmt.Sprintf("the folder pin wins for %s: %s in %s; the lock has %s", d.Name, p.Version, b.tilde(p.File), e.Version)})
	}
	return out
}

// commandCollisions gives a collision for each command that two declared
// tools give. The tool that gets the link comes first in Tools.
func (b *Bed) commandCollisions() []Collision {
	tools := map[string][]string{}
	var order []string
	for _, d := range b.linkOrder() {
		for _, c := range b.binCommands(d) {
			if len(tools[c]) == 0 {
				order = append(order, c)
			}
			if !slices.Contains(tools[c], d.Name) {
				tools[c] = append(tools[c], d.Name)
			}
		}
	}
	slices.Sort(order)
	var out []Collision
	for _, c := range order {
		if ts := tools[c]; len(ts) > 1 {
			out = append(out, Collision{Kind: CollisionOneCommand, Command: c, Tools: ts,
				Note: fmt.Sprintf("%s give %s; %s gets the link. Set bins: in one entry to choose", strings.Join(ts, " and "), c, ts[0])})
		}
	}
	return out
}

// folderPins reads the pin files in dir and in each folder above it, up to
// the user home. The nearest pin of each runtime wins.
func (b *Bed) folderPins(dir string) map[string]folderPin {
	out := map[string]folderPin{}
	if dir == "" {
		return out
	}
	home := filepath.Clean(b.env.Home)
	for d := filepath.Clean(dir); ; d = filepath.Dir(d) {
		for _, name := range pinFileNames() {
			p := filepath.Join(d, name)
			for rt, v := range readPinFile(p) {
				if _, ok := out[rt]; !ok {
					out[rt] = folderPin{File: p, Version: v}
				}
			}
		}
		if d == home || filepath.Dir(d) == d {
			return out
		}
	}
}

// copyLabel names the manager and the version of a copy.
func (b *Bed) copyLabel(p manager.Package) string {
	if p.Manager == "" {
		return strings.TrimSpace("no manager " + p.Version)
	}
	return strings.TrimSpace(b.ManagerLabel(p.Manager) + " " + p.Version)
}

// pinAccepts compares the numbers that a folder pin gives with the lock,
// up to the depth of the match. A pin of 20 accepts 20.11.0.
func pinAccepts(m Match, locked, pin string) bool {
	l, p := ParseVersion(locked), ParseVersion(pin)
	if len(l.Parts) == 0 || len(p.Parts) == 0 {
		return l.Raw == p.Raw
	}
	depth := map[Match]int{MatchExact: 3, MatchMajor: 1}[m]
	if depth == 0 {
		depth = 2
	}
	for i := range min(depth, len(p.Parts)) {
		if l.part(i) != p.part(i) {
			return false
		}
	}
	return true
}

// isRuntime is true for a tool that a folder pin can set.
func isRuntime(tool string) bool {
	switch tool {
	case "node", "python", "ruby", "go", "bun", "deno", "java":
		return true
	}
	return false
}

// pinFileNames are the pin files in the order of priority in one folder.
func pinFileNames() []string {
	return []string{"mise.toml", ".mise.toml", ".tool-versions", ".nvmrc", ".node-version", ".python-version", ".ruby-version"}
}

// readPinFile gives the runtime versions that one pin file sets. A missing
// file or a file that does not parse sets none.
func readPinFile(path string) map[string]string {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	out := map[string]string{}
	set := func(name, version string) {
		switch name = strings.TrimPrefix(name, "core:"); name {
		case "nodejs":
			name = "node"
		case "golang":
			name = "go"
		}
		if isRuntime(name) && version != "" {
			if _, ok := out[name]; !ok {
				out[name] = version
			}
		}
	}
	switch base := filepath.Base(path); base {
	case "mise.toml", ".mise.toml":
		var doc struct {
			Tools map[string]any `toml:"tools"`
		}
		if toml.Unmarshal(data, &doc) != nil {
			return nil
		}
		for name, v := range doc.Tools {
			set(name, tomlVersion(v))
		}
	case ".tool-versions":
		for _, l := range pinLines(data) {
			if f := strings.Fields(l); len(f) >= 2 {
				set(f[0], f[1])
			}
		}
	default:
		if ls := pinLines(data); len(ls) > 0 {
			set(map[string]string{".nvmrc": "node", ".node-version": "node", ".python-version": "python", ".ruby-version": "ruby"}[base], ls[0])
		}
	}
	return out
}

// tomlVersion reads the version of a mise [tools] value: a text, a list
// (the first wins) or a table with version.
func tomlVersion(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case []any:
		if len(x) > 0 {
			return tomlVersion(x[0])
		}
	case map[string]any:
		return tomlVersion(x["version"])
	}
	return ""
}

// pinLines gives the lines of a pin file with no comments and no blank
// lines.
func pinLines(data []byte) []string {
	var out []string
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		l, _, _ := strings.Cut(sc.Text(), "#")
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

// sameFile is true when two paths reach one file.
func sameFile(a, b string) bool {
	ra, err1 := filepath.EvalSymlinks(a)
	rb, err2 := filepath.EvalSymlinks(b)
	if err1 != nil || err2 != nil {
		return a == b
	}
	return ra == rb
}
