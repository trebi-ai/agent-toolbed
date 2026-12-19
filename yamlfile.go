package toolbed

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// yamlFile is a YAML file that a person edits. An edit changes only the
// lines of one entry, so the comments, the blank lines and the order of the
// other entries stay as they are.
type yamlFile struct {
	path string
	src  []byte
	root *yaml.Node
}

// readYAMLFile reads path. A missing file gives the text of empty.
func readYAMLFile(path, empty string) (*yamlFile, error) {
	src, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		src = []byte(empty)
	} else if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	f := &yamlFile{path: path}
	if err := f.parse(src); err != nil {
		return nil, err
	}
	return f, nil
}

func (f *yamlFile) parse(src []byte) error {
	var doc yaml.Node
	if err := yaml.Unmarshal(src, &doc); err != nil {
		return fmt.Errorf("%w: %s: %w", ErrInvalid, f.path, err)
	}
	if doc.Kind == 0 {
		doc = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}}
	}
	if len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return fmt.Errorf("%w: %s: the file is not a mapping", ErrInvalid, f.path)
	}
	f.src, f.root = src, &doc
	return nil
}

// top is the mapping at the top of the file.
func (f *yamlFile) top() *yaml.Node { return f.root.Content[0] }

func (f *yamlFile) errorf(n *yaml.Node, format string, a ...any) error {
	return fmt.Errorf("%w: %s line %d: %s", ErrInvalid, f.path, n.Line, fmt.Sprintf(format, a...))
}

// setEntry writes entry i of mapping m again from its nodes. The comment
// lines above the key stay.
func (f *yamlFile) setEntry(m *yaml.Node, i int) error {
	k := m.Content[i]
	_, end := f.entryLines(m, i)
	text, err := encodeEntry(k, m.Content[i+1], k.Column-1)
	if err != nil {
		return err
	}
	return f.splice(k.Line, end, text)
}

// deleteEntry removes entry i of mapping m and the comment lines above it.
func (f *yamlFile) deleteEntry(m *yaml.Node, i int) error {
	start, end := f.entryLines(m, i)
	return f.splice(start, end, nil)
}

// appendEntry adds key and value after the last entry of the block mapping
// m. m must have one entry or more.
func (f *yamlFile) appendEntry(m *yaml.Node, key, value *yaml.Node) error {
	last := len(m.Content) - 2
	_, end := f.entryLines(m, last)
	text, err := encodeEntry(key, value, m.Content[last].Column-1)
	if err != nil {
		return err
	}
	return f.splice(end+1, end, text)
}

// appendTop adds key and value at the end of the file.
func (f *yamlFile) appendTop(key, value *yaml.Node) error {
	text, err := encodeEntry(key, value, 0)
	if err != nil {
		return err
	}
	n := len(splitLines(f.src))
	return f.splice(n+1, n, text)
}

// insertTop adds a top-level entry after version. Without version, the
// entry goes at the end of the file.
func (f *yamlFile) insertTop(key string, value *yaml.Node) error {
	text, err := encodeEntry(scalar(key), value, 0)
	if err != nil {
		return err
	}
	top := f.top()
	if vi := keyIndex(top, "version"); vi >= 0 {
		_, end := f.entryLines(top, vi)
		return f.splice(end+1, end, text)
	}
	return f.appendTop(scalar(key), value)
}

// entryLines gives the first and the last line (1-based) of entry i of m.
// The first line is the first comment line above the key at the column of
// the key. The entry ends before the next line at that column or less.
// Blank lines at the end do not count.
func (f *yamlFile) entryLines(m *yaml.Node, i int) (int, int) {
	lines := splitLines(f.src)
	k := m.Content[i]
	col := k.Column - 1
	start := k.Line
	for start > 1 {
		l := lines[start-2]
		if indent(l) != col || !strings.HasPrefix(strings.TrimSpace(l), "#") {
			break
		}
		start--
	}
	end := k.Line
	for n := k.Line + 1; n <= len(lines); n++ {
		l := lines[n-1]
		if strings.TrimSpace(l) == "" {
			continue
		}
		if indent(l) <= col {
			break
		}
		end = n
	}
	return start, end
}

// splice replaces the lines first to last (1-based, inclusive) with text,
// then parses the file again. last below first inserts text before first.
func (f *yamlFile) splice(first, last int, text []byte) error {
	lines := splitLines(f.src)
	var b bytes.Buffer
	for _, l := range lines[:first-1] {
		b.WriteString(l)
	}
	b.Write(text)
	for _, l := range lines[max(last, first-1):] {
		b.WriteString(l)
	}
	return f.parse(b.Bytes())
}

// save writes the file when its bytes change.
func (f *yamlFile) save() error { return writeFile(f.path, f.src) }

// encodeEntry gives "key: value" as YAML lines with col spaces before each.
func encodeEntry(key, value *yaml.Node, col int) ([]byte, error) {
	k := *key
	k.HeadComment = ""
	m := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{&k, value}}
	var b bytes.Buffer
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	if err := enc.Encode(m); err != nil {
		return nil, fmt.Errorf("encode %s: %w", key.Value, err)
	}
	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("encode %s: %w", key.Value, err)
	}
	pad := strings.Repeat(" ", col)
	var out bytes.Buffer
	for _, l := range splitLines(b.Bytes()) {
		if strings.TrimSpace(l) != "" {
			out.WriteString(pad)
		}
		out.WriteString(l)
	}
	return out.Bytes(), nil
}

// splitLines splits src after each line break. The last line always ends
// with a line break.
func splitLines(src []byte) []string {
	s := string(src)
	if s != "" && !strings.HasSuffix(s, "\n") {
		s += "\n"
	}
	return strings.SplitAfter(s, "\n")[:strings.Count(s, "\n")]
}

func indent(l string) int { return len(l) - len(strings.TrimLeft(l, " ")) }

// writeFile writes data through a temporary file and a rename, and keeps the
// mode of the old file (0600 for a new one). It writes nothing when the bytes
// do not change.
func writeFile(path string, data []byte) error {
	mode := os.FileMode(0o600)
	if old, err := os.ReadFile(path); err == nil {
		if bytes.Equal(old, data) {
			return nil
		}
		if st, err := os.Stat(path); err == nil {
			mode = st.Mode().Perm()
		}
	}
	return writeFileMode(path, data, mode)
}

// writeFileMode writes data through a temporary file and a rename, with mode.
func writeFileMode(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("make %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*")
	if err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	defer os.Remove(tmp.Name()) //nolint:errcheck // gone after the rename
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close() // the write error wins
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close() // the chmod error wins
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

// removeSkill removes the skills part of a tool entry in the tools mapping.
// It gives false when the part is not there.
func (f *yamlFile) removeSkill(tool string) (bool, error) {
	return f.removePart(tool, "skills")
}

// removePart removes one part of a tool entry in the tools mapping.
func (f *yamlFile) removePart(tool, key string) (bool, error) {
	top := f.top()
	ti := keyIndex(top, "tools")
	if ti < 0 {
		return false, nil
	}
	tools := top.Content[ti+1]
	if tools.Kind != yaml.MappingNode {
		return false, nil
	}
	i := keyIndex(tools, tool)
	if i < 0 {
		return false, nil
	}
	entry := tools.Content[i+1]
	if entry.Kind != yaml.MappingNode {
		return false, nil
	}
	si := keyIndex(entry, key)
	if si < 0 {
		return false, nil
	}
	entry.Content = slices.Delete(entry.Content, si, si+2)
	if len(entry.Content) == 0 {
		tools.Content[i+1] = &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null"}
	}
	return true, f.setEntry(tools, i)
}
