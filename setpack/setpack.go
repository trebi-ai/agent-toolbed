// Package setpack writes the tar of a tool set. A set holds the config,
// the lock, and the copies of the skills that have no public source. It
// imports nothing from this repository.
package setpack

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// Format is the manifest format that this build writes.
const Format = 1

// DefaultMaxBytes bounds an archive when maxBytes is zero.
const DefaultMaxBytes int64 = 64 << 20

// Errors of Open for a file that is not a valid set.
var (
	ErrNotSet     = errors.New("setpack: not a set")
	ErrHash       = errors.New("setpack: hash mismatch")
	ErrUnsafePath = errors.New("setpack: unsafe path")
	ErrTooLarge   = errors.New("setpack: too large")
	ErrFormat     = errors.New("setpack: unsupported format")
)

// Names in a set.
const (
	ManifestName = "manifest.json"
	ConfigName   = "toolbed.yaml"
	LockName     = "toolbed.lock"
	SkillsDir    = "skills/"
)

// archiveFile is one file of an opened set.
type archiveFile struct {
	data []byte
	mode fs.FileMode
	link string
}

// Archive is a set that Open read. Config and Lock are the two parts of
// the set that the receiver reads with the tool.
type Archive struct {
	Manifest Manifest
	Config   []byte
	Lock     []byte
	files    map[string]archiveFile
}

// Manifest is the first entry of a set archive. Files maps each path in
// the set to its hash, for example sha256:<hex>.
type Manifest struct {
	Format         int               `json:"format"`
	Name           string            `json:"name"`
	Created        time.Time         `json:"created"`
	ToolbedVersion string            `json:"toolbed_version,omitempty"`
	Files          map[string]string `json:"files"`
}

// Writer buffers the files of a set, then writes the gzip tar at Close.
type Writer struct {
	tw    *tar.Writer
	gz    *gzip.Writer
	files map[string]string
	buf   map[string][]byte
	modes map[string]fs.FileMode
	links map[string]string
}

// SecretFileError is a file that looks like a secret or a private key.
type SecretFileError struct {
	Path string `json:"path"`
	Why  string `json:"why"`
}

func (e *SecretFileError) Error() string {
	return fmt.Sprintf("setpack: %s looks like a secret: %s", e.Path, e.Why)
}

// ErrLinkOutside is a link whose target is outside its folder.
var ErrLinkOutside = errors.New("setpack: a link points out of its folder")

// SkillCopy is the result of copying one skill folder into a set.
type SkillCopy struct {
	Name    string   `json:"name"`
	Files   int      `json:"files"`
	Bytes   int64    `json:"bytes"`
	Skipped []string `json:"skipped,omitempty"`
}

// NewWriter makes a writer that sends the gzip tar to w.
func NewWriter(w io.Writer) *Writer {
	gz := gzip.NewWriter(w)
	return &Writer{
		tw:    tar.NewWriter(gz),
		gz:    gz,
		files: map[string]string{},
		buf:   map[string][]byte{},
		modes: map[string]fs.FileMode{},
		links: map[string]string{},
	}
}

// Open reads a set: a gzip tar with manifest.json first, or a config with
// a top lock: key. It checks each file against the manifest and refuses a
// file that the manifest does not list, an unsafe path, and more than
// maxBytes (zero is 64 MiB).
func Open(r io.Reader, maxBytes int64) (*Archive, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBytes
	}
	if r == nil {
		return nil, ErrNotSet
	}
	data, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("setpack: read: %w", err)
	}
	if int64(len(data)) > maxBytes {
		return nil, ErrTooLarge
	}
	if len(data) >= 2 && data[0] == 0x1f && data[1] == 0x8b {
		return openTar(data, maxBytes)
	}
	return openYAML(data)
}

func openTar(data []byte, maxBytes int64) (*Archive, error) { //nolint:funcorder // near Open
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNotSet, err)
	}
	defer gz.Close() //nolint:errcheck // read only
	tr := tar.NewReader(gz)
	hdr, err := tr.Next()
	if err != nil || hdr.Name != ManifestName {
		return nil, ErrNotSet
	}
	raw, err := io.ReadAll(io.LimitReader(tr, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%w: manifest: %w", ErrNotSet, err)
	}
	if int64(len(raw)) > maxBytes {
		return nil, ErrTooLarge
	}
	a := &Archive{files: map[string]archiveFile{}}
	if err := json.Unmarshal(raw, &a.Manifest); err != nil {
		return nil, fmt.Errorf("%w: manifest: %w", ErrNotSet, err)
	}
	if a.Manifest.Format > Format {
		return nil, fmt.Errorf("%w: format %d", ErrFormat, a.Manifest.Format)
	}
	seen := map[string]bool{}
	if err := readTarFiles(a, tr, maxBytes, seen); err != nil {
		return nil, err
	}
	for _, name := range slices.Sorted(mapKeys(a.Manifest.Files)) {
		if !seen[name] {
			return nil, fmt.Errorf("%w: %s is missing", ErrHash, name)
		}
	}
	a.Config = a.files[ConfigName].data
	a.Lock = a.files[LockName].data
	return a, nil
}

func readTarFiles(a *Archive, tr *tar.Reader, maxBytes int64, seen map[string]bool) error { //nolint:funcorder // near Open
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("%w: %w", ErrNotSet, err)
		}
		name, err := cleanSetPath(hdr.Name)
		if err != nil {
			return err
		}
		if hdr.Typeflag == tar.TypeDir {
			continue
		}
		switch hdr.Typeflag {
		case tar.TypeReg, tar.TypeSymlink:
		default:
			return fmt.Errorf("%w: %s: special file", ErrUnsafePath, name)
		}
		want, ok := a.Manifest.Files[name]
		if !ok {
			return fmt.Errorf("%w: %s is not in the manifest", ErrNotSet, name)
		}
		data, link, err := readTarEntry(hdr, tr, name, maxBytes)
		if err != nil {
			return err
		}
		if hashBytes(data) != want {
			return fmt.Errorf("%w: %s", ErrHash, name)
		}
		mode := fs.FileMode(hdr.Mode).Perm()
		a.files[name] = archiveFile{data: data, mode: mode, link: link}
		seen[name] = true
	}
}

func readTarEntry(hdr *tar.Header, tr *tar.Reader, name string, maxBytes int64) ([]byte, string, error) { //nolint:funcorder // near Open
	if hdr.Typeflag == tar.TypeSymlink {
		if err := checkSetLink(name, hdr.Linkname); err != nil {
			return nil, "", err
		}
		return []byte(hdr.Linkname), hdr.Linkname, nil
	}
	data, err := io.ReadAll(io.LimitReader(tr, maxBytes+1))
	if err != nil {
		return nil, "", fmt.Errorf("%w: %s: %w", ErrNotSet, name, err)
	}
	if int64(len(data)) > maxBytes {
		return nil, "", ErrTooLarge
	}
	return data, "", nil
}

func openYAML(data []byte) (*Archive, error) { //nolint:funcorder // near Open
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, ErrNotSet
	}
	root := doc.Content[0]
	i := -1
	for j := 0; j+1 < len(root.Content); j += 2 {
		if root.Content[j].Value == "lock" {
			i = j
			break
		}
	}
	if i < 0 {
		return nil, ErrNotSet
	}
	lock, err := encodeSetNode(root.Content[i+1])
	if err != nil {
		return nil, ErrNotSet
	}
	root.Content = append(root.Content[:i], root.Content[i+2:]...)
	cfg, err := encodeSetNode(root)
	if err != nil {
		return nil, ErrNotSet
	}
	return &Archive{Config: cfg, Lock: lock, files: map[string]archiveFile{
		ConfigName: {data: cfg, mode: 0o644},
		LockName:   {data: lock, mode: 0o644},
	}}, nil
}

func encodeSetNode(n *yaml.Node) ([]byte, error) { //nolint:funcorder // near Open
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(n); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Skills gives the names of the skill folders in the set, sorted.
func (a *Archive) Skills() []string {
	seen := map[string]bool{}
	for name := range a.files {
		rest, ok := strings.CutPrefix(name, SkillsDir)
		if !ok {
			continue
		}
		skill, _, _ := strings.Cut(rest, "/")
		if skill != "" {
			seen[skill] = true
		}
	}
	return slices.Sorted(mapKeys(seen))
}

// Unpack writes the set into dir through dir.partial. Folders have mode
// 0700 and files keep their mode bits, masked by 0755.
func (a *Archive) Unpack(dir string) error {
	if a == nil || dir == "" {
		return ErrNotSet
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		return fmt.Errorf("setpack: make %s: %w", filepath.Dir(dir), err)
	}
	partial := dir + ".partial"
	_ = os.RemoveAll(partial) // a failed earlier unpack
	if err := os.Mkdir(partial, 0o700); err != nil {
		return fmt.Errorf("setpack: make %s: %w", partial, err)
	}
	ok := false
	defer func() {
		if !ok {
			_ = os.RemoveAll(partial) // the unpack error wins
		}
	}()
	for _, name := range slices.Sorted(mapKeys(a.files)) {
		f := a.files[name]
		dst := filepath.Join(partial, filepath.FromSlash(name))
		if !pathInside(partial, dst) {
			return fmt.Errorf("%w: %s", ErrUnsafePath, name)
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return fmt.Errorf("setpack: make %s: %w", filepath.Dir(dst), err)
		}
		if f.link != "" {
			if err := os.Symlink(f.link, dst); err != nil {
				return fmt.Errorf("setpack: link %s: %w", name, err)
			}
			continue
		}
		if err := writeUnpackFile(dst, f.data, f.mode&0o755); err != nil {
			return err
		}
	}
	if err := os.Rename(partial, dir); err != nil {
		return fmt.Errorf("setpack: rename %s: %w", dir, err)
	}
	ok = true
	return nil
}

func writeUnpackFile(dst string, data []byte, mode fs.FileMode) error { //nolint:funcorder // near Unpack
	if err := os.WriteFile(dst, data, 0o600); err != nil {
		return fmt.Errorf("setpack: write %s: %w", dst, err)
	}
	if err := os.Chmod(dst, mode); err != nil {
		return fmt.Errorf("setpack: mode %s: %w", dst, err)
	}
	return nil
}

func mapKeys[V any](m map[string]V) func(func(string) bool) { //nolint:funcorder // near Unpack
	return func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

func cleanSetPath(name string) (string, error) { //nolint:funcorder // near Unpack
	n := strings.ReplaceAll(name, `\`, "/")
	if strings.HasPrefix(n, "/") || (len(n) >= 2 && n[1] == ':') {
		return "", fmt.Errorf("%w: %s", ErrUnsafePath, name)
	}
	clean := path.Clean(n)
	if clean == "." || clean == "" || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("%w: %s", ErrUnsafePath, name)
	}
	for _, part := range strings.Split(clean, "/") {
		if part == ".." {
			return "", fmt.Errorf("%w: %s", ErrUnsafePath, name)
		}
	}
	return clean, nil
}

func checkSetLink(name, target string) error { //nolint:funcorder // near Unpack
	t := strings.ReplaceAll(target, `\`, "/")
	if t == "" || strings.HasPrefix(t, "/") || (len(t) >= 2 && t[1] == ':') {
		return fmt.Errorf("%w: link %s -> %s", ErrUnsafePath, name, target)
	}
	rest, ok := strings.CutPrefix(name, SkillsDir)
	if !ok {
		return fmt.Errorf("%w: link %s -> %s", ErrUnsafePath, name, target)
	}
	skill, _, hasSlash := strings.Cut(rest, "/")
	if skill == "" || !hasSlash {
		return fmt.Errorf("%w: link %s -> %s", ErrUnsafePath, name, target)
	}
	root := path.Join(SkillsDir, skill)
	resolved := path.Clean(path.Join(path.Dir(name), t))
	if resolved == root || !strings.HasPrefix(resolved, root+"/") {
		return fmt.Errorf("%w: link %s -> %s", ErrUnsafePath, name, target)
	}
	return nil
}

func pathInside(root, p string) bool { //nolint:funcorder // near Unpack
	rel, err := filepath.Rel(root, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// AddFile adds one file to the set. It refuses a file that looks like a
// secret.
func (w *Writer) AddFile(name string, data []byte, mode fs.FileMode) error {
	clean, err := cleanName(name)
	if err != nil {
		return err
	}
	if clean == ManifestName {
		return fmt.Errorf("setpack: %s is written by Close", ManifestName)
	}
	if err := CheckSecret(clean, data); err != nil {
		return err
	}
	return w.add(clean, data, mode, "")
}

// AddDir copies a skill folder into the set under skills/<name>/. It
// keeps the file modes, keeps a link inside src, and skips .git,
// node_modules, and .DS_Store.
func (w *Writer) AddDir(name, src string) (SkillCopy, error) {
	if err := checkSkillName(name); err != nil {
		return SkillCopy{}, err
	}
	root := filepath.Clean(src)
	st, err := os.Stat(root)
	if err != nil {
		return SkillCopy{}, fmt.Errorf("setpack: read %s: %w", src, err)
	}
	if !st.IsDir() {
		return SkillCopy{}, fmt.Errorf("setpack: %s is not a folder", src)
	}
	out := SkillCopy{Name: name}
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return fmt.Errorf("setpack: %s: %w", p, err)
		}
		if p == root {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return fmt.Errorf("setpack: %s: %w", p, err)
		}
		relSlash := filepath.ToSlash(rel)
		if skipName(d.Name()) {
			out.Skipped = append(out.Skipped, relSlash)
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		return w.addDirEntry(&out, name, root, p, relSlash, d)
	})
	if err != nil {
		return SkillCopy{}, err
	}
	return out, nil
}

// Close writes manifest.json first, then the files in name order. It fills
// Files, Format, and Created when they are empty.
func (w *Writer) Close(m Manifest) error {
	if m.Format == 0 {
		m.Format = Format
	}
	if m.Created.IsZero() {
		m.Created = time.Now().UTC().Truncate(time.Second)
	}
	m.Files = make(map[string]string, len(w.files))
	for k, v := range w.files {
		m.Files[k] = v
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return fmt.Errorf("setpack: manifest: %w", err)
	}
	now := m.Created
	if err := writeReg(w.tw, ManifestName, append(data, '\n'), 0o644, now); err != nil {
		return err
	}
	names := slices.Sorted(func(yield func(string) bool) {
		for n := range w.buf {
			if n != ManifestName && !yield(n) {
				return
			}
		}
	})
	for _, n := range names {
		if link, ok := w.links[n]; ok {
			if err := writeSymlink(w.tw, n, link, now); err != nil {
				return err
			}
			continue
		}
		if err := writeReg(w.tw, n, w.buf[n], w.modes[n], now); err != nil {
			return err
		}
	}
	if err := w.tw.Close(); err != nil {
		return fmt.Errorf("setpack: %w", err)
	}
	if err := w.gz.Close(); err != nil {
		return fmt.Errorf("setpack: %w", err)
	}
	return nil
}

// CheckSecret refuses a file name or head that looks like a secret. The
// name checks have no case; the head must hold a private key marker.
func CheckSecret(name string, head []byte) error {
	if why := secretName(name); why != "" {
		return &SecretFileError{Path: name, Why: why}
	}
	if bytes.Contains(head, []byte("-----BEGIN")) && bytes.Contains(head, []byte("PRIVATE KEY-----")) {
		return &SecretFileError{Path: name, Why: "the content holds a private key"}
	}
	return nil
}

func (w *Writer) addDirEntry(out *SkillCopy, name, root, p, rel string, d fs.DirEntry) error {
	archive := path.Join(SkillsDir, name, rel)
	if d.Type()&fs.ModeSymlink != 0 {
		link, err := os.Readlink(p)
		if err != nil {
			return fmt.Errorf("setpack: read link %s: %w", p, err)
		}
		if err := checkLink(root, p, link); err != nil {
			return err
		}
		if err := w.add(archive, []byte(link), 0o777, link); err != nil {
			return err
		}
		out.Files++
		return nil
	}
	fi, err := d.Info()
	if err != nil {
		return fmt.Errorf("setpack: stat %s: %w", p, err)
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("setpack: %s: unsupported file type %v", p, fi.Mode().Type())
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return fmt.Errorf("setpack: read %s: %w", p, err)
	}
	if err := CheckSecret(d.Name(), data); err != nil {
		var se *SecretFileError
		if errors.As(err, &se) {
			se.Path = archive
		}
		return err
	}
	if err := w.add(archive, data, fi.Mode().Perm(), ""); err != nil {
		return err
	}
	out.Files++
	out.Bytes += int64(len(data))
	return nil
}

func (w *Writer) add(name string, data []byte, mode fs.FileMode, link string) error {
	w.buf[name] = bytes.Clone(data)
	w.files[name] = hashBytes(data)
	w.modes[name] = mode.Perm()
	if link != "" {
		w.links[name] = link
	}
	return nil
}

func writeReg(tw *tar.Writer, name string, data []byte, mode fs.FileMode, now time.Time) error {
	h := &tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: int64(mode.Perm()), Size: int64(len(data)), ModTime: now}
	if err := tw.WriteHeader(h); err != nil {
		return fmt.Errorf("setpack: %s: %w", name, err)
	}
	if _, err := tw.Write(data); err != nil {
		return fmt.Errorf("setpack: %s: %w", name, err)
	}
	return nil
}

func writeSymlink(tw *tar.Writer, name, link string, now time.Time) error {
	h := &tar.Header{Typeflag: tar.TypeSymlink, Name: name, Linkname: link, Mode: 0o777, ModTime: now}
	if err := tw.WriteHeader(h); err != nil {
		return fmt.Errorf("setpack: %s: %w", name, err)
	}
	return nil
}

func secretName(name string) string {
	full := strings.ToLower(strings.ReplaceAll(name, `\`, "/"))
	base := path.Base(full)
	switch {
	case base == ".env" || strings.HasPrefix(base, ".env."):
		return "the name is an env file"
	case strings.HasSuffix(base, ".pem"), strings.HasSuffix(base, ".key"),
		strings.HasSuffix(base, ".p12"), strings.HasSuffix(base, ".pfx"),
		strings.HasSuffix(base, ".kdbx"):
		return "the name is a key or certificate file"
	case strings.HasPrefix(base, "id_rsa"), strings.HasPrefix(base, "id_ed25519"),
		strings.HasPrefix(base, "id_ecdsa"):
		return "the name is a private key"
	case base == ".netrc" || base == ".npmrc" || base == ".pypirc":
		return "the name is a credentials file"
	case strings.HasPrefix(base, "credentials") && strings.HasSuffix(base, ".json"):
		return "the name is a credentials file"
	case strings.Contains(full, "token") || strings.Contains(full, "secret"):
		return "the name holds token or secret"
	}
	return ""
}

func cleanName(name string) (string, error) {
	n := strings.ReplaceAll(name, `\`, "/")
	if strings.HasPrefix(n, "/") || strings.Contains(n, ":") && len(n) >= 2 && n[1] == ':' {
		return "", fmt.Errorf("setpack: path %q is absolute", name)
	}
	clean := path.Clean(n)
	if clean == "." || clean == "" || strings.HasPrefix(clean, "../") || clean == ".." {
		return "", fmt.Errorf("setpack: bad path %q", name)
	}
	for _, part := range strings.Split(clean, "/") {
		if part == ".." {
			return "", fmt.Errorf("setpack: path %q holds a parent segment", name)
		}
	}
	return clean, nil
}

func checkSkillName(name string) error {
	if name == "" || name == "." || strings.ContainsAny(name, `/\`) || strings.Contains(name, "..") {
		return fmt.Errorf("setpack: bad skill name %q", name)
	}
	return nil
}

func skipName(name string) bool {
	return name == ".git" || name == "node_modules" || name == ".DS_Store"
}

func checkLink(root, linkPath, target string) error {
	if filepath.IsAbs(target) || strings.HasPrefix(target, "/") {
		return fmt.Errorf("%w: %s -> %s", ErrLinkOutside, linkPath, target)
	}
	resolved := filepath.Clean(filepath.Join(filepath.Dir(linkPath), target))
	rel, err := filepath.Rel(root, resolved)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("%w: %s -> %s", ErrLinkOutside, linkPath, target)
	}
	return nil
}

func hashBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}
