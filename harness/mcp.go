package harness

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"

	toml "github.com/pelletier/go-toml/v2"

	"github.com/trebi-ai/agent-toolbed/internal/fileedit"
	agentwire "github.com/trebi-ai/agent-wire"
)

// MCPTargets gives the agent applications whose user MCP file the ledger
// writes, in a fixed order.
func MCPTargets() []ID { return []ID{Claude, ClaudeDesktop, Codex, OpenCode, Grok} }

// MCPEntry is one user MCP server that the ledger writes. It holds no env
// values and no headers.
type MCPEntry struct {
	Name    string
	Tool    string
	Command string
	Args    []string
	URL     string
}

// MCPState is the state of one MCP entry in a harness file.
type MCPState string

// The states of one MCP entry.
const (
	MCPPlacedOK MCPState = "placed"
	MCPYours    MCPState = "yours"
	MCPEdited   MCPState = "edited"
	MCPManual   MCPState = "manual"
	MCPGap      MCPState = "gap"
)

// MCPPlacement is what one harness file has or needs for one server. Manual
// is the entry text to add by hand.
type MCPPlacement struct {
	Harness ID       `json:"harness"`
	File    string   `json:"file"`
	Name    string   `json:"name"`
	State   MCPState `json:"state"`
	Changed bool     `json:"changed"`
	Backup  string   `json:"backup,omitempty"`
	Manual  string   `json:"manual,omitempty"`
}

// FoundMCP is one MCP entry that a harness file has.
type FoundMCP struct {
	Harness ID       `json:"harness"`
	File    string   `json:"file"`
	Name    string   `json:"name"`
	Command string   `json:"command,omitempty"`
	Args    []string `json:"args,omitempty"`
	URL     string   `json:"url,omitempty"`
	Owned   bool     `json:"owned"`
}

// MCPConfig reads, writes, and removes the user MCP entries of one harness
// file.
type MCPConfig struct {
	file   MCPFile
	ed     *fileedit.Editor
	placed *Placed
}

// NewMCPConfig makes the user MCP config of one file.
func NewMCPConfig(f MCPFile, ed *fileedit.Editor, placed *Placed) *MCPConfig {
	return &MCPConfig{file: f, ed: ed, placed: placed}
}

// Apply writes the wanted entries of the file and removes the owned
// entries that are no longer wanted. An entry of the user always wins.
func (c *MCPConfig) Apply(ctx context.Context, want []MCPEntry) ([]MCPPlacement, error) {
	_ = ctx
	if c.isGap() {
		return []MCPPlacement{{Harness: c.file.Harness, File: c.file.Path, State: MCPGap}}, nil
	}
	put, data, changed, err := c.plan(want, true)
	if err != nil {
		return nil, err
	}
	if changed {
		var backup string
		ed, err := c.ed.Edit(c.file.Path, func([]byte) ([]byte, bool, error) {
			return data, true, nil
		})
		if err != nil {
			return nil, err
		}
		backup = ed.Backup
		for i := range put {
			if put[i].Changed {
				put[i].Backup = backup
			}
		}
	}
	return put, nil
}

// Remove removes the owned entries of the file and its mcp block.
func (c *MCPConfig) Remove(ctx context.Context) ([]MCPPlacement, error) {
	_ = ctx
	if c.isGap() {
		return []MCPPlacement{{Harness: c.file.Harness, File: c.file.Path, State: MCPGap}}, nil
	}
	recs := c.owned()
	if len(recs) == 0 {
		return nil, nil
	}
	data, err := readMCPFile(c.file.Path)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(recs))
	for _, rec := range recs {
		names = append(names, rec.Name)
	}
	out, err := c.removeData(data, names)
	if err != nil {
		return nil, err
	}
	changed := !bytes.Equal(out, data)
	var backup string
	if changed {
		ed, err := c.ed.Edit(c.file.Path, func([]byte) ([]byte, bool, error) {
			return out, true, nil
		})
		if err != nil {
			return nil, err
		}
		backup = ed.Backup
	}
	placements := make([]MCPPlacement, 0, len(recs))
	for _, rec := range recs {
		placements = append(placements, MCPPlacement{
			Harness: c.file.Harness, File: c.file.Path, Name: rec.Name,
			State: MCPPlacedOK, Changed: changed, Backup: backup,
		})
	}
	if c.placed != nil {
		for _, rec := range recs {
			c.placed.DropMCP(c.file.Harness, rec.Name)
		}
	}
	return placements, nil
}

// Status gives the states of Apply and writes nothing.
func (c *MCPConfig) Status(ctx context.Context, want []MCPEntry) ([]MCPPlacement, error) {
	_ = ctx
	if c.isGap() {
		return []MCPPlacement{{Harness: c.file.Harness, File: c.file.Path, State: MCPGap}}, nil
	}
	put, _, _, err := c.plan(want, false)
	if err != nil {
		return nil, err
	}
	return put, nil
}

func (c *MCPConfig) isGap() bool {
	return c.file.Harness == OMP || c.file.Path == "" || c.file.Format == "" || c.file.Key == "" || c.file.Shape == ""
}

// owned gives the placed entries of this harness.
func (c *MCPConfig) owned() []PlacedMCP {
	if c.placed == nil {
		return nil
	}
	var out []PlacedMCP
	for _, m := range c.placed.MCP {
		if m.Harness == c.file.Harness {
			out = append(out, m)
		}
	}
	return out
}

// plan computes the placements and the new file bytes. With write false it
// changes no placed record.
func (c *MCPConfig) plan(want []MCPEntry, write bool) ([]MCPPlacement, []byte, bool, error) {
	data, err := readMCPFile(c.file.Path)
	if err != nil {
		return nil, nil, false, err
	}
	existing, parseErr := c.parse(data)
	if parseErr != nil {
		return c.manualPlacements(want), data, false, nil
	}
	exByName := map[string]agentwire.MCPServer{}
	var exOrder []string
	for _, s := range existing {
		if _, seen := exByName[s.Name]; !seen {
			exOrder = append(exOrder, s.Name)
		}
		exByName[s.Name] = s
	}
	placedByName := map[string]PlacedMCP{}
	for _, rec := range c.owned() {
		placedByName[rec.Name] = rec
	}
	var outside map[string]bool
	var blockOrder []string
	var blockByName map[string]string
	if c.file.Format == "toml" {
		blk := fileedit.Block{Name: "mcp"}
		body, _ := blk.Body(data)
		blockByName, blockOrder = splitMCPChunks(body, c.file.Key)
		outside = c.outsideNames(data)
	}
	return c.planServers(want, data, exByName, exOrder, placedByName, outside, blockByName, blockOrder, write)
}

type mcpWriteItem struct {
	entry   MCPEntry
	server  agentwire.MCPServer
	hash    string
	changed bool
}

func (c *MCPConfig) planServers(want []MCPEntry, data []byte, ex map[string]agentwire.MCPServer,
	exOrder []string, placed map[string]PlacedMCP, outside map[string]bool,
	blockByName map[string]string, blockOrder []string, write bool) ([]MCPPlacement, []byte, bool, error) {
	wantNames := map[string]bool{}
	written := map[string]mcpWriteItem{}
	var wantOrder []string
	var placements []MCPPlacement
	for _, w := range want {
		if wantNames[w.Name] {
			continue
		}
		wantNames[w.Name] = true
		wantOrder = append(wantOrder, w.Name)
		pl, item, ok := c.planWant(w, ex, placed, outside)
		if ok {
			written[w.Name] = item
		}
		placements = append(placements, pl)
	}
	dropPlacements, drops := c.planDrops(exOrder, wantNames, ex, placed)
	placements = append(placements, dropPlacements...)
	out, err := c.render(data, wantOrder, written, drops, blockByName, blockOrder)
	if err != nil {
		return nil, nil, false, err
	}
	if write && c.placed != nil {
		c.recordPlaced(wantOrder, written, drops)
	}
	return placements, out, !bytes.Equal(out, data), nil
}

func (c *MCPConfig) planWant(w MCPEntry, ex map[string]agentwire.MCPServer,
	placed map[string]PlacedMCP, outside map[string]bool) (MCPPlacement, mcpWriteItem, bool) {
	server := c.wantServer(w)
	hash := mcpHash(server)
	pl := MCPPlacement{Harness: c.file.Harness, File: c.file.Path, Name: w.Name}
	old, exists := ex[w.Name]
	rec, owned := placed[w.Name]
	switch {
	case outside != nil && outside[w.Name]:
		pl.State = MCPYours
	case exists && !owned:
		pl.State = MCPYours
	case exists && owned && mcpHash(old) != rec.SHA256:
		pl.State = MCPEdited
	default:
		changed := !exists || mcpHash(old) != hash
		pl.State, pl.Changed = MCPPlacedOK, changed
		return pl, mcpWriteItem{entry: w, server: server, hash: hash, changed: changed}, true
	}
	return pl, mcpWriteItem{}, false
}

func (c *MCPConfig) planDrops(exOrder []string, wantNames map[string]bool,
	ex map[string]agentwire.MCPServer, placed map[string]PlacedMCP) ([]MCPPlacement, []string) {
	var placements []MCPPlacement
	var drops []string
	for _, name := range exOrder {
		if wantNames[name] {
			continue
		}
		rec, owned := placed[name]
		if !owned {
			placements = append(placements, MCPPlacement{Harness: c.file.Harness, File: c.file.Path, Name: name, State: MCPYours})
			continue
		}
		if mcpHash(ex[name]) != rec.SHA256 {
			placements = append(placements, MCPPlacement{Harness: c.file.Harness, File: c.file.Path, Name: name, State: MCPEdited})
			continue
		}
		drops = append(drops, name)
		placements = append(placements, MCPPlacement{Harness: c.file.Harness, File: c.file.Path, Name: name, State: MCPPlacedOK, Changed: true})
	}
	return placements, drops
}

func (c *MCPConfig) recordPlaced(wantOrder []string, written map[string]mcpWriteItem, drops []string) {
	for _, n := range wantOrder {
		w, ok := written[n]
		if !ok {
			continue
		}
		c.placed.SetMCP(PlacedMCP{Harness: c.file.Harness, File: c.file.Path, Name: n, Tool: w.entry.Tool, SHA256: w.hash})
	}
	for _, n := range drops {
		c.placed.DropMCP(c.file.Harness, n)
	}
}

// render gives the new file bytes for the written entries and the drops.
func (c *MCPConfig) render(data []byte, wantOrder []string, written map[string]mcpWriteItem,
	drops []string, blockByName map[string]string, blockOrder []string) ([]byte, error) {
	if c.file.Format == "toml" {
		return c.renderTOML(data, wantOrder, written, drops, blockByName, blockOrder)
	}
	out := data
	var servers []agentwire.MCPServer
	for _, name := range wantOrder {
		w, ok := written[name]
		if ok && w.changed {
			servers = append(servers, w.server)
		}
	}
	var err error
	if len(servers) > 0 {
		out, err = agentwire.SetUserMCP(c.file.wire, out, servers)
		if err != nil {
			return nil, fmt.Errorf("edit %s: %w", c.file.Path, err)
		}
	}
	if len(drops) > 0 {
		out, err = agentwire.DropUserMCP(c.file.wire, out, drops)
		if err != nil {
			return nil, fmt.Errorf("edit %s: %w", c.file.Path, err)
		}
	}
	return out, nil
}

func (c *MCPConfig) renderTOML(data []byte, wantOrder []string, written map[string]mcpWriteItem,
	drops []string, blockByName map[string]string, blockOrder []string) ([]byte, error) {
	dropSet := map[string]bool{}
	for _, n := range drops {
		dropSet[n] = true
	}
	generated := map[string]string{}
	for name, w := range written {
		if !w.changed {
			continue
		}
		table, err := agentwire.MCPTables(c.file.wire, []agentwire.MCPServer{w.server})
		if err != nil {
			return nil, fmt.Errorf("edit %s: %w", c.file.Path, err)
		}
		generated[name] = table
	}
	var pieces []string
	used := map[string]bool{}
	for _, name := range blockOrder {
		if dropSet[name] {
			continue
		}
		if g, ok := generated[name]; ok {
			pieces = append(pieces, g)
			used[name] = true
			continue
		}
		pieces = append(pieces, blockByName[name])
	}
	for _, name := range wantOrder {
		if used[name] {
			continue
		}
		g, ok := generated[name]
		if !ok {
			continue
		}
		pieces = append(pieces, g)
	}
	body := joinMCPChunks(pieces)
	blk := fileedit.Block{Name: "mcp"}
	if body == "" {
		out, _ := blk.Remove(data)
		return out, nil
	}
	out, _ := blk.Apply(data, body)
	return out, nil
}

func (c *MCPConfig) outsideNames(data []byte) map[string]bool {
	blk := fileedit.Block{Name: "mcp"}
	out, _ := blk.Remove(data)
	servers, err := c.parse(out)
	if err != nil {
		return nil
	}
	names := map[string]bool{}
	for _, s := range servers {
		names[s.Name] = true
	}
	return names
}

func (c *MCPConfig) manualPlacements(want []MCPEntry) []MCPPlacement {
	out := make([]MCPPlacement, 0, len(want))
	for _, w := range want {
		server := c.wantServer(w)
		out = append(out, MCPPlacement{
			Harness: c.file.Harness, File: c.file.Path, Name: w.Name,
			State: MCPManual, Manual: c.manualText(server),
		})
	}
	return out
}

func (c *MCPConfig) manualText(s agentwire.MCPServer) string {
	if c.file.Format == "toml" {
		out, err := agentwire.MCPTables(c.file.wire, []agentwire.MCPServer{s})
		if err == nil {
			return out
		}
		return ""
	}
	out, err := agentwire.SetUserMCP(c.file.wire, []byte("{}"), []agentwire.MCPServer{s})
	if err == nil {
		return string(out) + "\n"
	}
	return ""
}

// wantServer gives the stored value of one wanted entry. Claude Desktop
// runs only stdio servers, so a remote want uses the bridge command.
func (c *MCPConfig) wantServer(w MCPEntry) agentwire.MCPServer {
	s := agentwire.MCPServer{Name: w.Name, Command: w.Command, Args: slices.Clone(w.Args), URL: w.URL}
	if s.URL != "" {
		if c.file.Shape == string(agentwire.MCPShapeClaudeDesktop) {
			s.URL = ""
		} else {
			s.Command, s.Args = "", nil
		}
	}
	return s
}

func (c *MCPConfig) parse(data []byte) ([]agentwire.MCPServer, error) {
	if c.file.Format == "toml" && len(bytes.TrimSpace(data)) > 0 {
		var doc map[string]any
		if err := toml.Unmarshal(data, &doc); err != nil {
			return nil, err
		}
	}
	return agentwire.UserMCPServers(c.file.wire, data)
}

func (c *MCPConfig) removeData(data []byte, names []string) ([]byte, error) {
	switch c.file.Format {
	case "json":
		return c.removeJSONMembers(data, names)
	case "toml":
		out, _ := (fileedit.Block{Name: "mcp"}).Remove(data)
		return out, nil
	default:
		return nil, fmt.Errorf("%w: MCP file format %q", agentwire.ErrUnsupported, c.file.Format)
	}
}

func (c *MCPConfig) removeJSONMembers(data []byte, names []string) ([]byte, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return data, nil
	}
	out, err := agentwire.DropUserMCP(c.file.wire, data, names)
	if err != nil {
		return nil, fmt.Errorf("edit %s: %w", c.file.Path, err)
	}
	if servers, perr := c.parse(out); perr == nil && len(servers) == 0 {
		if trimmed, ok := dropJSONKey(out, c.file.Key); ok {
			out = trimmed
		}
	}
	return out, nil
}

// ReadMCP reads the user MCP entries of each installed harness. Cursor is
// read too. A file that does not parse gives no row.
func ReadMCP(f Facts, placed *Placed) ([]FoundMCP, error) {
	var out []FoundMCP
	for _, id := range f.InstalledIDs() {
		file, ok := f.MCPFile(id)
		if !ok {
			continue
		}
		data, err := os.ReadFile(file.Path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", file.Path, err)
		}
		servers, err := agentwire.UserMCPServers(file.wire, data)
		if err != nil {
			continue
		}
		for _, s := range servers {
			owned := placed != nil
			if owned {
				_, owned = placed.MCPEntry(id, s.Name)
			}
			out = append(out, FoundMCP{
				Harness: id, File: file.Path, Name: s.Name, Command: s.Command,
				Args: slices.Clone(s.Args), URL: s.URL, Owned: owned,
			})
		}
	}
	return out, nil
}

func joinMCPChunks(pieces []string) string {
	if len(pieces) == 0 {
		return ""
	}
	parts := make([]string, 0, len(pieces))
	for _, p := range pieces {
		t := strings.TrimRight(p, "\r\n")
		if t == "" {
			continue
		}
		parts = append(parts, t)
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, "\n\n") + "\n"
}

// dropJSONKey removes one top-level member of a JSON object and keeps the
// other bytes.
func dropJSONKey(data []byte, key string) ([]byte, bool) {
	i := skipJSONSpace(data, 0)
	if i >= len(data) || data[i] != '{' {
		return data, false
	}
	start, end, prevComma, ok := findJSONKey(data, i+1, key)
	if !ok || start < 0 {
		return data, false
	}
	if prevComma >= 0 && prevComma < start {
		s := prevComma
		for s > 0 && isJSONSpace(data[s-1]) {
			s--
		}
		return removeJSONRange(data, s, end), true
	}
	j := skipJSONSpace(data, end)
	if j < len(data) && data[j] == ',' {
		j = skipJSONSpace(data, j+1)
	}
	return removeJSONRange(data, start, j), true
}

func findJSONKey(data []byte, i int, key string) (start, end, prevComma int, ok bool) {
	start, end, prevComma = -1, -1, -1
	for i < len(data) {
		i = skipJSONSpace(data, i)
		if i < len(data) && data[i] == ',' {
			prevComma = i
			i++
			continue
		}
		if i >= len(data) || data[i] == '}' {
			return start, end, prevComma, true
		}
		keyStart := i
		name, next, scanOK := scanJSONStringBytes(data, i)
		if !scanOK {
			return 0, 0, -1, false
		}
		i = skipJSONSpace(data, next)
		if i >= len(data) || data[i] != ':' {
			return 0, 0, -1, false
		}
		i = skipJSONSpace(data, i+1)
		valEnd, valOK := skipJSONValueBytes(data, i)
		if !valOK {
			return 0, 0, -1, false
		}
		i = valEnd
		if name == key {
			start, end = keyStart, valEnd
		}
	}
	return start, end, prevComma, true
}

func skipJSONSpace(data []byte, i int) int {
	for i < len(data) && isJSONSpace(data[i]) {
		i++
	}
	return i
}

func isJSONSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n'
}

func removeJSONRange(data []byte, start, end int) []byte {
	out := append([]byte{}, data[:start]...)
	return append(out, data[end:]...)
}

func scanJSONStringBytes(data []byte, i int) (string, int, bool) {
	if i >= len(data) || data[i] != '"' {
		return "", i, false
	}
	start := i
	i++
	for i < len(data) {
		switch data[i] {
		case '\\':
			i += 2
			continue
		case '"':
			var s string
			if err := json.Unmarshal(data[start:i+1], &s); err != nil {
				return "", i, false
			}
			return s, i + 1, true
		}
		i++
	}
	return "", i, false
}

func skipJSONValueBytes(data []byte, i int) (int, bool) {
	if i >= len(data) {
		return i, false
	}
	if data[i] == '"' {
		_, next, ok := scanJSONStringBytes(data, i)
		return next, ok
	}
	if data[i] == '{' || data[i] == '[' {
		depth := 0
		for i < len(data) {
			switch data[i] {
			case '"':
				_, next, ok := scanJSONStringBytes(data, i)
				if !ok {
					return i, false
				}
				i = next
				continue
			case '{', '[':
				depth++
			case '}', ']':
				depth--
				if depth == 0 {
					return i + 1, true
				}
			}
			i++
		}
		return i, false
	}
	start := i
	for i < len(data) && !bytes.ContainsRune([]byte(" \t\r\n,}]"), rune(data[i])) {
		i++
	}
	return i, i > start
}

func readMCPFile(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return data, nil
}

func mcpHash(s agentwire.MCPServer) string {
	b, err := json.Marshal(s)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// splitMCPChunks splits the body of an mcp block into one chunk for each
// table name below key.
func splitMCPChunks(body, key string) (map[string]string, []string) {
	chunks := map[string]string{}
	var order []string
	var curName string
	var cur strings.Builder
	flush := func() {
		if curName != "" {
			chunks[curName] = cur.String()
			order = append(order, curName)
		}
		cur.Reset()
		curName = ""
	}
	for _, line := range strings.SplitAfter(body, "\n") {
		if name, ok := mcpTableHeader(line, key); ok {
			flush()
			curName = name
		}
		if curName != "" {
			cur.WriteString(line)
		}
	}
	flush()
	return chunks, order
}

func mcpTableHeader(line, key string) (string, bool) {
	trim := strings.TrimSpace(line)
	if len(trim) < 2 || trim[0] != '[' || trim[len(trim)-1] != ']' || strings.HasPrefix(trim, "[[") {
		return "", false
	}
	inner := strings.TrimSpace(trim[1 : len(trim)-1])
	rest, ok := strings.CutPrefix(inner, key+".")
	if !ok {
		return "", false
	}
	name, _, _ := strings.Cut(rest, ".")
	if name == "" {
		return "", false
	}
	return name, true
}
