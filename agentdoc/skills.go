// Package agentdoc prints and writes the skill of this tool for agents in
// the skill standard form. Print writes the text. Setup writes pointer
// skills. Export writes the full text. The text is part of the binary, so it
// always matches the version that runs.
package agentdoc

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// File is one sub-file of a skill.
type File struct {
	Name  string `json:"name"`
	Title string `json:"title"`
	Size  int    `json:"size"`
}

// Skill is one skill: SKILL.md and its sub-files.
type Skill struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Size        int    `json:"size"`
	Files       []File `json:"files,omitempty"`
	folder      string
}

// skillFile is the main file of each skill.
const skillFile = "SKILL.md"

// SharedLines is the fixed text of a pointer skill: the two paragraphs and
// the bullets. Pointer replaces <cli> and <name> with the program and skill
// names.
const SharedLines = "The `<cli>` CLI holds the full skill text for its own version. This file is only a pointer.\n\n" +
	"Before you use `<cli>`, run the command for the task and follow its output. Do not work from memory.\n\n" +
	"- Run `<cli> skills` to list all skills with their sub-files.\n" +
	"- A link such as `[<FILE>](<FILE>)` in the output means `<cli> skills <name>/<FILE>`.\n" +
	"- If the `<cli>` command is not found, ask the user to install it.\n"

//go:embed toolbed/*.md
var files embed.FS

var ErrUnknownRef = errors.New("skills: unknown ref")

// Reserved holds the words that a ref cannot use as a topic. The skills
// command reads them as subcommands or flags.
var Reserved = []string{"commands", "export", "ls", "scan", "undo"} //nolint:gochecknoglobals // the one list of reserved words

// List gives the skills, sorted by name, with their sub-files sorted by
// name.
func List() ([]Skill, error) {
	dirs, err := fs.ReadDir(files, ".")
	if err != nil {
		return nil, fmt.Errorf("read the skills: %w", err)
	}
	var out []Skill
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		s, err := load(d.Name())
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, nil
}

// Print writes the index with no refs. With refs, it writes each ref, with
// a blank line between two refs. A ref is a skill name, for SKILL.md with
// no front matter, or <skill>/<FILE>.md. program is the command line in
// the text, and version is its version.
func Print(w io.Writer, program, version string, refs []string) error {
	all, err := List()
	if err != nil {
		return err
	}
	var b bytes.Buffer
	if len(refs) == 0 {
		index(&b, program, version, all)
	}
	for i, ref := range refs {
		if i > 0 {
			b.WriteString("\n")
		}
		if err := printRef(&b, program, all, ref); err != nil {
			return err
		}
	}
	_, err = w.Write(b.Bytes())
	return err
}

// Refs gives each valid ref.
func Refs() ([]string, error) {
	all, err := List()
	if err != nil {
		return nil, err
	}
	var out []string
	for _, s := range all {
		out = append(out, s.Name)
		for _, f := range s.Files {
			out = append(out, s.Name+"/"+f.Name)
		}
	}
	return out, nil
}

// Pointer gives the pointer bytes in the standard format. It has no
// version.
func Pointer(program string, s Skill) ([]byte, error) {
	if s.Name == "" {
		return nil, errors.New("skill has no name")
	}
	if s.Description == "" {
		return nil, errors.New("skill has no description")
	}
	subs := slices.Clone(s.Files)
	slices.SortFunc(subs, func(a, b File) int { return strings.Compare(a.Name, b.Name) })
	var b bytes.Buffer
	fmt.Fprintf(&b, "---\nname: %s\ndescription: %s\n---\n\n# %s\n\n", s.Name, s.Description, s.Name)
	shared := strings.ReplaceAll(SharedLines, "<cli>", program)
	shared = strings.ReplaceAll(shared, "<name>", s.Name)
	head, bullets, ok := strings.Cut(shared, "- Run ")
	if !ok {
		return nil, errors.New("the pointer template has no bullets")
	}
	b.WriteString(head)
	b.WriteString("| Task | Command |\n|---|---|\n")
	fmt.Fprintf(&b, "| Guide: setup and the main commands | `%s skills %s` |\n", program, s.Name)
	for _, f := range subs {
		fmt.Fprintf(&b, "| %s | `%s skills %s/%s` |\n", f.Title, program, s.Name, f.Name)
	}
	b.WriteString("\n- Run ")
	b.WriteString(bullets)
	return b.Bytes(), nil
}

// Setup writes the pointer skill of each skill to <dir>/<name>/SKILL.md and
// removes the other files that Export writes there. It changes no other
// file. It gives the paths that it wrote.
func Setup(dir, program string) ([]string, error) {
	all, err := List()
	if err != nil {
		return nil, err
	}
	var out []string
	for _, s := range all {
		ptr, err := Pointer(program, s)
		if err != nil {
			return out, err
		}
		folder := filepath.Join(dir, s.Name)
		if err := os.MkdirAll(folder, 0o755); err != nil {
			return out, fmt.Errorf("create %s: %w", folder, err)
		}
		dst := filepath.Join(folder, skillFile)
		if err := writeAtomic(dst, ptr); err != nil {
			return out, err
		}
		out = append(out, dst)
		for _, f := range s.Files {
			p := filepath.Join(folder, f.Name)
			if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return out, fmt.Errorf("remove %s: %w", p, err)
			}
		}
	}
	return out, nil
}

// Export writes SKILL.md and each sub-file byte for byte into
// <dir>/<name>/ and removes each other *.md in that folder. It gives the
// paths that it wrote.
func Export(dir string) ([]string, error) {
	all, err := List()
	if err != nil {
		return nil, err
	}
	var out []string
	for _, s := range all {
		folder := filepath.Join(dir, s.Name)
		if err := os.MkdirAll(folder, 0o755); err != nil {
			return out, fmt.Errorf("create %s: %w", folder, err)
		}
		names := make([]string, 0, 1+len(s.Files))
		names = append(names, skillFile)
		for _, f := range s.Files {
			names = append(names, f.Name)
		}
		src := s.folder
		if src == "" {
			src = s.Name
		}
		keep := make(map[string]bool, len(names))
		for _, name := range names {
			data, err := files.ReadFile(path.Join(src, name))
			if err != nil {
				return out, fmt.Errorf("read skill %s: %w", src, err)
			}
			dst := filepath.Join(folder, name)
			if err := writeAtomic(dst, data); err != nil {
				return out, err
			}
			keep[name] = true
			out = append(out, dst)
		}
		entries, err := os.ReadDir(folder)
		if err != nil {
			return out, fmt.Errorf("read %s: %w", folder, err)
		}
		for _, e := range entries {
			if e.IsDir() || filepath.Ext(e.Name()) != ".md" || keep[e.Name()] {
				continue
			}
			p := filepath.Join(folder, e.Name())
			if err := os.Remove(p); err != nil {
				return out, fmt.Errorf("remove %s: %w", p, err)
			}
		}
	}
	return out, nil
}

func load(name string) (Skill, error) {
	top, err := files.ReadFile(path.Join(name, skillFile))
	if err != nil {
		return Skill{}, fmt.Errorf("read skill %s: %w", name, err)
	}
	front, _ := splitFront(string(top))
	s := Skill{Name: front["name"], Description: front["description"], Size: len(top), folder: name}
	if s.Name == "" {
		s.Name = name
	}
	des, err := fs.ReadDir(files, name)
	if err != nil {
		return Skill{}, fmt.Errorf("read skill %s: %w", name, err)
	}
	for _, de := range des {
		if de.Name() == skillFile || de.IsDir() {
			continue
		}
		data, err := files.ReadFile(path.Join(name, de.Name()))
		if err != nil {
			return Skill{}, fmt.Errorf("read skill %s: %w", name, err)
		}
		s.Files = append(s.Files, File{Name: de.Name(), Title: title(string(data)), Size: len(data)})
	}
	return s, nil
}

func index(b *bytes.Buffer, program, version string, all []Skill) {
	if version == "" {
		version = "devel"
	}
	count := fmt.Sprintf("%d skills", len(all))
	if len(all) == 1 {
		count = "1 skill"
	}
	fmt.Fprintf(b, "# %s skills\n\n%s %s has %s. Print one with `%s skills <skill>`. Print a sub-file with `%s skills <skill>/<FILE>.md`.\n",
		program, program, version, count, program, program)
	for _, s := range all {
		fmt.Fprintf(b, "\n## %s (%s, %s)\n%s\n", s.Name, skillFile, kb(s.Size), s.Description)
		if len(s.Files) > 0 {
			b.WriteString("Sub-files:\n")
		}
		for _, f := range s.Files {
			fmt.Fprintf(b, "- %s (%s): %s\n", f.Name, kb(f.Size), f.Title)
		}
	}
}

func printRef(b *bytes.Buffer, program string, all []Skill, ref string) error {
	name, file, _ := strings.Cut(ref, "/")
	if file == "" {
		file = skillFile
	}
	var skill *Skill
	for i := range all {
		if all[i].Name == name {
			skill = &all[i]
		}
	}
	data, err := files.ReadFile(path.Join(name, file))
	if skill == nil || err != nil || strings.Contains(file, "/") {
		refs, _ := Refs() //nolint:errcheck // List worked above, so Refs works
		return fmt.Errorf("%w %q; valid refs: %s", ErrUnknownRef, ref, strings.Join(refs, ", "))
	}
	text := string(data)
	fmt.Fprintf(b, "# Skill: %s (%s)\n", name, file)
	if file == skillFile {
		_, text = splitFront(text)
		subs := make([]string, len(skill.Files))
		for i, f := range skill.Files {
			subs[i] = fmt.Sprintf("`%s skills %s/%s`", program, name, f.Name)
		}
		if len(subs) > 0 {
			fmt.Fprintf(b, "Sub-files: %s\n", strings.Join(subs, ", "))
		}
	}
	if len(skill.Files) > 0 {
		f := skill.Files[0].Name
		fmt.Fprintf(b, "Links such as [%s](%s) in this text mean: run `%s skills %s/%s`.\n", f, f, program, name, f)
	}
	b.WriteString("\n" + strings.TrimLeft(text, "\n"))
	return nil
}

// writeAtomic writes data to dst through a temporary file and a rename.
func writeAtomic(dst string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(dst), "."+filepath.Base(dst)+"-*")
	if err != nil {
		return fmt.Errorf("write %s: %w", dst, err)
	}
	tmp := f.Name()
	fail := func(err error) error {
		_ = f.Close()
		_ = os.Remove(tmp)
		return fmt.Errorf("write %s: %w", dst, err)
	}
	if _, err := f.Write(data); err != nil {
		return fail(err)
	}
	if err := f.Chmod(0o644); err != nil {
		return fail(err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("write %s: %w", dst, err)
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("write %s: %w", dst, err)
	}
	return nil
}

// splitFront splits a front matter of flat "key: value" lines from the
// text.
func splitFront(text string) (map[string]string, string) {
	out := map[string]string{}
	rest, ok := strings.CutPrefix(text, "---\n")
	if !ok {
		return out, text
	}
	head, body, ok := strings.Cut(rest, "\n---\n")
	if !ok {
		return out, text
	}
	for _, l := range strings.Split(head, "\n") {
		if k, v, ok := strings.Cut(l, ":"); ok {
			out[strings.TrimSpace(k)] = strings.Trim(strings.TrimSpace(v), `"'`)
		}
	}
	return out, body
}

// title gives the first "# " heading.
func title(text string) string {
	for _, l := range strings.Split(text, "\n") {
		if t, ok := strings.CutPrefix(l, "# "); ok {
			return strings.TrimSpace(t)
		}
	}
	return ""
}

// kb gives the size in KB with one decimal.
func kb(n int) string { return fmt.Sprintf("%.1f KB", float64(n)/1024) }
