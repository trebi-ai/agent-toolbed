package fileedit

import (
	"bytes"
	"strings"
)

// span is one marked block: the index of its Begin line and of its End
// line.
type span struct{ begin, end int }

const beginNote = " managed; remove with `toolbed hook remove`"

// Block is one named marked block in a file. The empty name gives the
// markers `# >>> toolbed >>>` and `# <<< toolbed <<<`; a name n gives
// `# >>> toolbed n >>>` and `# <<< toolbed n <<<`.
type Block struct {
	Name string
}

// Begin is the marker that opens the block.
func (b Block) Begin() string {
	if b.Name == "" {
		return "# >>> toolbed >>>"
	}
	return "# >>> toolbed " + b.Name + " >>>"
}

// End is the marker that closes the block.
func (b Block) End() string {
	if b.Name == "" {
		return "# <<< toolbed <<<"
	}
	return "# <<< toolbed " + b.Name + " <<<"
}

// Apply removes each block of this name and adds one block with body at
// the end. It keeps each block of another name byte for byte, and keeps
// the line ending of the file. A file with no newline at the end gets one
// before the block, and the block has none, so Remove gives the same bytes
// back. changed is false when the bytes stay the same. A file with a
// broken block of this name stays as it is: see Count.
func (b Block) Apply(content []byte, body string) ([]byte, bool) {
	if _, broken := b.Count(content); broken {
		return content, false
	}
	out, _ := b.Remove(content)
	eol := lineEnding(content)
	lines := append([]string{b.Begin() + beginNote}, strings.Split(strings.TrimRight(body, "\n"), "\n")...)
	lines = append(lines, b.End())
	var buf bytes.Buffer
	buf.Write(out)
	if len(out) > 0 && !bytes.HasSuffix(out, []byte("\n")) {
		buf.WriteString(eol + strings.Join(lines, eol))
	} else {
		buf.WriteString(strings.Join(lines, eol) + eol)
	}
	return buf.Bytes(), !bytes.Equal(buf.Bytes(), content)
}

// Remove removes each line of this block from a Begin line to the next End
// line, and nothing else. A Begin line with no End line stays. Lines of
// other blocks stay byte for byte.
func (b Block) Remove(content []byte) ([]byte, bool) {
	lines, spans, _ := b.scan(content)
	if len(spans) == 0 {
		return content, false
	}
	var buf bytes.Buffer
	next := 0
	for _, s := range spans {
		for _, l := range lines[next:s.begin] {
			buf.WriteString(l)
		}
		next = s.end + 1
		if !strings.HasSuffix(lines[s.end], "\n") {
			// Apply added the line ending before a block at the end of a
			// file with no newline.
			out := strings.TrimSuffix(strings.TrimSuffix(buf.String(), "\n"), "\r")
			buf.Reset()
			buf.WriteString(out)
		}
	}
	for _, l := range lines[next:] {
		buf.WriteString(l)
	}
	return buf.Bytes(), true
}

// Count gives the count of the blocks of this name. broken is true when a
// Begin line of this name has no End line.
func (b Block) Count(content []byte) (blocks int, broken bool) {
	_, spans, broken := b.scan(content)
	return len(spans), broken
}

// Body gives the lines between the markers of the first block of this
// name.
func (b Block) Body(content []byte) (string, bool) {
	lines, spans, _ := b.scan(content)
	if len(spans) == 0 {
		return "", false
	}
	var out strings.Builder
	for _, l := range lines[spans[0].begin+1 : spans[0].end] {
		out.WriteString(strings.TrimRight(l, "\r\n") + "\n")
	}
	return out.String(), true
}

// scan splits the content into lines with their endings and finds the
// blocks of this name. A Begin line in a block of this name, or with no
// End line, is broken. Lines of another block do not count.
func (b Block) scan(content []byte) ([]string, []span, bool) {
	lines := strings.SplitAfter(string(content), "\n")
	if n := len(lines); n > 0 && lines[n-1] == "" {
		lines = lines[:n-1]
	}
	begin, end := b.Begin(), b.End()
	var spans []span
	broken := false
	for i := 0; i < len(lines); i++ {
		if !isMarker(lines[i], begin) {
			continue
		}
		endLine := -1
		for j := i + 1; j < len(lines); j++ {
			if isMarker(lines[j], begin) {
				break
			}
			if isMarker(lines[j], end) {
				endLine = j
				break
			}
		}
		if endLine < 0 {
			broken = true
			continue
		}
		spans = append(spans, span{i, endLine})
		i = endLine
	}
	return lines, spans, broken
}

// isMarker is true for the marker itself or the marker and a note after a
// space.
func isMarker(line, marker string) bool {
	t := strings.TrimSpace(line)
	return t == marker || strings.HasPrefix(t, marker+" ")
}

// lineEnding gives \r\n for a file that uses it, else \n.
func lineEnding(content []byte) string {
	if bytes.Contains(content, []byte("\r\n")) {
		return "\r\n"
	}
	return "\n"
}
