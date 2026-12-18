// Package agentdoc prints the skill of this tool for agents in the skill standard form.
// The text is part of the binary, so it always matches the version that
// runs. It links nothing and writes no file.
package agentdoc

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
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
}

// skillFile is the main file of each skill.
const skillFile = "SKILL.md"

//go:embed toolbed/*.md
var files embed.FS

var ErrUnknownRef = errors.New("skills: unknown ref")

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

func load(name string) (Skill, error) {
	top, err := files.ReadFile(path.Join(name, skillFile))
	if err != nil {
		return Skill{}, fmt.Errorf("read skill %s: %w", name, err)
	}
	front, _ := splitFront(string(top))
	s := Skill{Name: front["name"], Description: front["description"], Size: len(top)}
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
