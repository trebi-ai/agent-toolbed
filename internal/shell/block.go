package shell

import (
	"bytes"
	"strings"
)

// span is one marked block: the index of its Begin line and of its End
// line.
type span struct{ begin, end int }

// The markers of the block. A line that starts with Begin opens a block,
// and the next line that starts with End closes it.
const (
	Begin = "# >>> agent-toolbed >>>"
	End   = "# <<< agent-toolbed <<<"
)

const beginNote = " managed; remove with `agent-toolbed hook remove`"

// Apply removes each marked block and adds one block with body at the end.
// It keeps the line ending of the file. A file with no newline at the end
// gets one before the block, and the block has none, so Remove gives the
// same bytes back. changed is false when the bytes stay the same. A file
// with a broken block stays as it is: see Count.
func Apply(content []byte, body string) ([]byte, bool) {
	if _, broken := Count(content); broken {
		return content, false
	}
	out, _ := Remove(content)
	eol := lineEnding(content)
	lines := append([]string{Begin + beginNote}, strings.Split(strings.TrimRight(body, "\n"), "\n")...)
	lines = append(lines, End)
	var b bytes.Buffer
	b.Write(out)
	if len(out) > 0 && !bytes.HasSuffix(out, []byte("\n")) {
		b.WriteString(eol + strings.Join(lines, eol))
	} else {
		b.WriteString(strings.Join(lines, eol) + eol)
	}
	return b.Bytes(), !bytes.Equal(b.Bytes(), content)
}

// Remove removes each line from a Begin line to the next End line, and
// nothing else. A Begin line with no End line stays.
func Remove(content []byte) ([]byte, bool) {
	lines, spans, _ := scan(content)
	if len(spans) == 0 {
		return content, false
	}
	var b bytes.Buffer
	next := 0
	for _, s := range spans {
		for _, l := range lines[next:s.begin] {
			b.WriteString(l)
		}
		next = s.end + 1
		if !strings.HasSuffix(lines[s.end], "\n") {
			// Apply added the line ending before a block at the end of a
			// file with no newline.
			out := strings.TrimSuffix(strings.TrimSuffix(b.String(), "\n"), "\r")
			b.Reset()
			b.WriteString(out)
		}
	}
	for _, l := range lines[next:] {
		b.WriteString(l)
	}
	return b.Bytes(), true
}

// Count gives the count of the marked blocks. broken is true when a Begin
// line has no End line.
func Count(content []byte) (blocks int, broken bool) {
	_, spans, broken := scan(content)
	return len(spans), broken
}

// Body gives the lines between the markers of the first block.
func Body(content []byte) (string, bool) {
	lines, spans, _ := scan(content)
	if len(spans) == 0 {
		return "", false
	}
	var b strings.Builder
	for _, l := range lines[spans[0].begin+1 : spans[0].end] {
		b.WriteString(strings.TrimRight(l, "\r\n") + "\n")
	}
	return b.String(), true
}

// scan splits the content into lines with their endings and finds the
// blocks. A Begin line in a block, or with no End line, is broken.
func scan(content []byte) ([]string, []span, bool) {
	lines := strings.SplitAfter(string(content), "\n")
	if n := len(lines); n > 0 && lines[n-1] == "" {
		lines = lines[:n-1]
	}
	var spans []span
	broken := false
	for i := 0; i < len(lines); i++ {
		if !isMarker(lines[i], Begin) {
			continue
		}
		end := -1
		for j := i + 1; j < len(lines); j++ {
			if isMarker(lines[j], Begin) {
				break
			}
			if isMarker(lines[j], End) {
				end = j
				break
			}
		}
		if end < 0 {
			broken = true
			continue
		}
		spans = append(spans, span{i, end})
		i = end
	}
	return lines, spans, broken
}

func isMarker(line, marker string) bool { return strings.HasPrefix(strings.TrimSpace(line), marker) }

// lineEnding gives \r\n for a file that uses it, else \n.
func lineEnding(content []byte) string {
	if bytes.Contains(content, []byte("\r\n")) {
		return "\r\n"
	}
	return "\n"
}
