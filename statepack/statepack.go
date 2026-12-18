// Package statepack moves the state folders of tools between machines. It
// packs the folders into one gzip tar with a manifest, and unpacks the tar
// into the same folders below the home of the new machine. A folder copy
// does not move a login that a tool keeps in the keychain of the system, so
// the package names those logins. It imports nothing from this repository.
package statepack

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

// Entry is one state folder of a tool. Path is as written in the config,
// for example ~/.sling. An entry with no Path has no folder: Packer.Plan
// only checks its login.
type Entry struct {
	Tool string
	Path string
	Skip []string
}

// Store is a store of the system that keeps a login outside the folder of
// a tool.
type Store string

// Login is a login that a folder copy does not move. Found is true when the
// probe found the item on this machine; it is false when this system has no
// probe. Detail gives the backend of the toolbed store. Command logs in
// again.
type Login struct {
	Tool    string `json:"tool"`
	Store   Store  `json:"store,omitempty"`
	Detail  string `json:"detail,omitempty"`
	Found   bool   `json:"found"`
	Command string `json:"command"`
}

// WarningCode names the kind of a warning.
type WarningCode string

// Warning is a problem that does not stop a pack or an unpack.
type Warning struct {
	Code WarningCode `json:"code"`
	Path string      `json:"path,omitempty"`
	Text string      `json:"text"`
}

// Skipped is a path that the skip list keeps out of the pack, with its size.
type Skipped struct {
	Rel   string `json:"rel"`
	Bytes int64  `json:"bytes"`
}

// Item is the plan of one state folder. Abs is the folder on this machine.
type Item struct {
	Tool     string    `json:"tool"`
	Path     string    `json:"path"`
	Abs      string    `json:"abs"`
	Exists   bool      `json:"exists"`
	Files    int       `json:"files"`
	Bytes    int64     `json:"bytes"`
	Skipped  []Skipped `json:"skipped,omitempty"`
	Warnings []Warning `json:"warnings,omitempty"`
	// dir is the folder of the item in the archive.
	dir  string
	skip []string
	// walk is the folders, files and links to pack, in walk order.
	walk []string
}

// Plan is what a pack writes. Bytes is the sum before compression.
type Plan struct {
	Items    []Item    `json:"items"`
	Bytes    int64     `json:"bytes"`
	Logins   []Login   `json:"logins,omitempty"`
	Warnings []Warning `json:"warnings,omitempty"`
}

// Manifest is the first entry of an archive. Platform is the platform of the
// machine that packed it, for example darwin-arm64. Needs are the tool names
// of the needs file, or the selected tools. NeedsFile is the needs file of
// the pack, below the home as ~/…, else its base name.
type Manifest struct {
	Format         int            `json:"format"`
	Created        time.Time      `json:"created"`
	Platform       string         `json:"platform"`
	ToolbedVersion string         `json:"toolbed_version"`
	NeedsFile      string         `json:"needs_file,omitempty"`
	Needs          []string       `json:"needs,omitempty"`
	Items          []ManifestItem `json:"items"`
	Logins         []Login        `json:"logins,omitempty"`
}

// ManifestItem is one state folder of an archive. Dir is its folder under
// files/ in the archive: the tool name, plus #<n> for a second folder of
// the same tool.
type ManifestItem struct {
	Tool  string   `json:"tool"`
	Dir   string   `json:"dir"`
	Path  string   `json:"path"`
	Files int      `json:"files"`
	Bytes int64    `json:"bytes"`
	Skip  []string `json:"skip,omitempty"`
}

const (
	StoreKeychain          Store = "keychain"
	StoreSecretService     Store = "secret-service"
	StoreCredentialManager Store = "credential-manager"
	StoreToolbed           Store = "toolbed"
)

const (
	WarnPathMissing WarningCode = "path_missing"
	WarnLinkOutside WarningCode = "link_outside"
	WarnSpecialFile WarningCode = "special_file"
	WarnLarge       WarningCode = "large"
	WarnChanged     WarningCode = "changed_during_pack"
	WarnNoPathHere  WarningCode = "no_path_here"
	WarnBadSkip     WarningCode = "bad_skip"
	// WarnNewerHere is a file of this machine that is newer than the file
	// of the archive. Unpack keeps it, unless OverwriteNewer is set.
	WarnNewerHere WarningCode = "newer_here"
)

// Format is the manifest format that this build writes and reads.
const Format = 1

// LargeBytes is the size above which a plan gets WarnLarge.
const LargeBytes int64 = 1 << 30

// Names in the archive.
const (
	archiveRoot  = "toolbed-state/"
	manifestName = archiveRoot + "manifest.json"
	lockName     = archiveRoot + "lock.yaml"
	filesPrefix  = archiveRoot + "files/"
)

var (
	ErrOutsideHome = errors.New("statepack: state path is not below the home folder")
	ErrUnsafePath  = errors.New("statepack: unsafe path in the archive")
	ErrFormat      = errors.New("statepack: not a state archive of a known format")
	ErrNoState     = errors.New("statepack: no state")
)

// homePath gives the folder of a state path below home, and the path as
// ~/<slash path>. The path is ~/…, or an absolute path below home.
func homePath(home, p string) (abs, tilde string, err error) {
	switch {
	case strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`):
		abs = filepath.Join(home, filepath.FromSlash(p[2:]))
	case filepath.IsAbs(p):
		abs = filepath.Clean(p)
	default:
		return "", "", fmt.Errorf("%w: %s", ErrOutsideHome, p)
	}
	rel, err := filepath.Rel(home, abs)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", "", fmt.Errorf("%w: %s", ErrOutsideHome, p)
	}
	return abs, "~/" + filepath.ToSlash(rel), nil
}
