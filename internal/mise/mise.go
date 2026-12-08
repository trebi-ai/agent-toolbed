// Package mise runs one pinned mise release in a private config root. It
// installs the tools of the lock in the user space, and it never uses a mise
// from the PATH of the user.
package mise

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	toml "github.com/pelletier/go-toml/v2"
)

// Mise is one mise program and its config root.
type Mise struct {
	path string
	root string
	env  []string
	log  *slog.Logger
}

// Tool is one tool for mise: the backend (for example aqua:jqlang/jq), the
// version, and the asset of each mise platform.
type Tool struct {
	Name    string
	Backend string
	Version string
	Assets  map[string]Asset
}

// Asset is the download of one platform. Checksum keeps the algorithm, for
// example sha256:5942….
type Asset struct {
	URL      string
	Checksum string
}

type pin struct {
	Asset  string
	SHA256 string
}

// Version is the pinned mise release.
const Version = "2026.12.2"

const (
	releaseURL     = "https://github.com/jdx/mise/releases/download/v" + Version + "/"
	queryTimeout   = 20 * time.Second
	lockTimeout    = 5 * time.Minute
	installTimeout = 30 * time.Minute
)

var (
	ErrChecksum = errors.New("mise: checksum does not match")
	ErrPlatform = errors.New("mise: no build for this platform")
)

//nolint:gochecknoglobals // pinned release facts
var pins = map[string]pin{
	"darwin-arm64":  {"mise-v2026.12.2-macos-arm64", "9acf9d2f2ffcaef48f49be45367e0651a40e87ace707694e2e0f3ac1ad3199e1"},
	"darwin-amd64":  {"mise-v2026.12.2-macos-x64", "0602242f9c7a694747be3ae72fd047acdca0a79881f3c3c1155f703e2c1056b0"},
	"linux-amd64":   {"mise-v2026.12.2-linux-x64-musl", "7eda4e5dbf03d08c435a2dc1bc95c70a2f1e03575584bf3e6faa92afcfdf0fd4"},
	"linux-arm64":   {"mise-v2026.12.2-linux-arm64-musl", "d39df3a7e7f1afca7200fb930144022e44ba6b5b2cbe29eda18e240877ce4c3f"},
	"windows-amd64": {"mise-v2026.12.2-windows-x64.zip", "063484e2546b582fa9601f197cffd165b7f9b3899d5efd9601aa4da04221f212"},
	"windows-arm64": {"mise-v2026.12.2-windows-arm64.zip", "4a734b51ca109ea3203a71d0dccc2486727f065adcaa36e35853efb459a96401"},
}

// New gives a Mise that runs program, with the root under cacheDir. Use it
// for a mise that the caller gives; Ensure gives the pinned release.
func New(program, cacheDir string) *Mise {
	return &Mise{path: program, root: rootDir(cacheDir), env: os.Environ(), log: slog.Default()}
}

// Ensure gives the pinned mise in <cacheDir>/mise/<Version>/mise, or
// mise.exe for a zip release. It downloads the release when the file is
// not there or its sha256 does not match the pin.
func Ensure(ctx context.Context, cacheDir, platform string, client *http.Client) (*Mise, error) {
	p, ok := pins[platform]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrPlatform, platform)
	}
	return ensure(ctx, cacheDir, p, client)
}

// Cached gives the pinned mise when it is in the cache. It never downloads.
func Cached(cacheDir, platform string) (*Mise, bool) {
	p, ok := pins[platform]
	if !ok {
		return nil, false
	}
	if !p.cached(cacheDir) {
		return nil, false
	}
	return New(p.program(cacheDir), cacheDir), true
}

// PlatformName maps a platform such as darwin-arm64 to the mise name
// macos-arm64.
func PlatformName(p string) (string, error) {
	goos, arch, ok := strings.Cut(p, "-")
	if !ok {
		return "", fmt.Errorf("%w: %s", ErrPlatform, p)
	}
	osName := map[string]string{"darwin": "macos", "linux": "linux", "windows": "windows"}[goos]
	archName := map[string]string{"amd64": "x64", "arm64": "arm64"}[arch]
	if osName == "" || archName == "" {
		return "", fmt.Errorf("%w: %s", ErrPlatform, p)
	}
	return osName + "-" + archName, nil
}

// FromPlatformName maps a mise platform name back, for example macos-x64 to
// darwin-amd64.
func FromPlatformName(name string) (string, error) {
	for p := range pins {
		if n, _ := PlatformName(p); n == name {
			return p, nil
		}
	}
	return "", fmt.Errorf("%w: %s", ErrPlatform, name)
}

func ensure(ctx context.Context, cacheDir string, p pin, client *http.Client) (*Mise, error) {
	path := p.program(cacheDir)
	if p.cached(cacheDir) {
		return New(path, cacheDir), nil
	}
	client = cmp.Or(client, http.DefaultClient)
	if !p.zip() {
		if err := download(ctx, client, releaseURL+p.Asset, path, p.SHA256); err != nil {
			return nil, err
		}
		return New(path, cacheDir), nil
	}
	archive := filepath.Join(filepath.Dir(path), p.Asset)
	if err := download(ctx, client, releaseURL+p.Asset, archive, p.SHA256); err != nil {
		return nil, err
	}
	defer os.Remove(archive) //nolint:errcheck // the stamp keeps the facts
	if err := p.unpack(archive, path); err != nil {
		return nil, err
	}
	return New(path, cacheDir), nil
}

// WithEnv gives a copy that runs mise with env, the env of the caller.
func (m *Mise) WithEnv(env []string, log *slog.Logger) *Mise {
	c := *m
	c.env = slices.Clone(env)
	c.log = cmp.Or(log, c.log)
	return &c
}

// WithRoot gives a copy that uses another private config root, so two
// calls can lock at the same time.
func (m *Mise) WithRoot(root string) *Mise {
	c := *m
	c.root = root
	return &c
}

// Path is the mise program.
func (m *Mise) Path() string { return m.path }

// Root is the private config root.
func (m *Mise) Root() string { return m.root }

// WriteRoot writes mise.toml with the tools, and mise.lock when a tool has
// assets. The keys of mise.lock that this package does not know stay.
func (m *Mise) WriteRoot(tools []Tool) error {
	if err := m.ensureRoot(); err != nil {
		return err
	}
	cfg := map[string]map[string]string{"tools": {}}
	for _, t := range tools {
		cfg["tools"][t.Backend] = t.Version
	}
	data, err := toml.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("encode mise.toml: %w", err)
	}
	if err := writeFile(filepath.Join(m.root, "mise.toml"), data, 0o600); err != nil {
		return err
	}
	lockPath := filepath.Join(m.root, "mise.lock")
	if !slices.ContainsFunc(tools, func(t Tool) bool { return len(t.Assets) > 0 }) {
		if err := os.Remove(lockPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove %s: %w", lockPath, err)
		}
		return nil
	}
	lf := lockFile{doc: map[string]any{}}
	if old, err := os.ReadFile(lockPath); err == nil {
		if lf, err = parseLockFile(old); err != nil {
			lf = lockFile{doc: map[string]any{}}
		}
	}
	lf.set(tools)
	data, err = lf.bytes()
	if err != nil {
		return err
	}
	return writeFile(lockPath, data, 0o600)
}

// Lock locks the tools on the mise platforms and gives each tool with the
// assets that mise found. A platform that is not in Assets has no build.
func (m *Mise) Lock(ctx context.Context, tools []Tool, platforms []string) ([]Tool, error) {
	if err := m.WriteRoot(tools); err != nil {
		return nil, err
	}
	if _, err := m.run(ctx, lockTimeout, "lock", "--platform", strings.Join(platforms, ",")); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(m.root, "mise.lock"))
	if err != nil {
		return nil, fmt.Errorf("mise lock: %w", err)
	}
	lf, err := parseLockFile(data)
	if err != nil {
		return nil, err
	}
	locked := lf.tools()
	out := make([]Tool, 0, len(tools))
	for _, t := range tools {
		i := slices.IndexFunc(locked, func(l Tool) bool { return l.Backend == t.Backend && l.Version == t.Version })
		if i < 0 {
			i = slices.IndexFunc(locked, func(l Tool) bool { return l.Backend == t.Backend })
		}
		if i < 0 {
			return nil, fmt.Errorf("mise lock: %s@%s is not in mise.lock", t.Backend, t.Version)
		}
		l := locked[i]
		l.Name = t.Name
		out = append(out, l)
	}
	return out, nil
}

// Install installs the tools in the default mise data folder. A tool with
// assets installs with --locked: mise uses only the URL of the lock and
// checks its checksum.
func (m *Mise) Install(ctx context.Context, tools []Tool) error {
	if err := m.WriteRoot(tools); err != nil {
		return err
	}
	var locked, plain []string
	for _, t := range tools {
		if len(t.Assets) > 0 {
			locked = append(locked, t.Backend+"@"+t.Version)
		} else {
			plain = append(plain, t.Backend+"@"+t.Version)
		}
	}
	if len(locked) > 0 {
		if _, err := m.run(ctx, installTimeout, append([]string{"install", "--locked"}, locked...)...); err != nil {
			return err
		}
	}
	if len(plain) > 0 {
		if _, err := m.run(ctx, installTimeout, append([]string{"install"}, plain...)...); err != nil {
			return err
		}
	}
	return nil
}

// Where gives the install folder of a tool.
func (m *Mise) Where(ctx context.Context, t Tool) (string, error) {
	out, err := m.run(ctx, queryTimeout, "where", t.Backend+"@"+t.Version)
	if err != nil {
		return "", err
	}
	dir, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	if dir == "" {
		return "", fmt.Errorf("mise where %s@%s: no folder", t.Backend, t.Version)
	}
	return strings.TrimSpace(dir), nil
}

// Registry gives the backends of a short name in mise order, with no asdf
// entries.
func (m *Mise) Registry(ctx context.Context, name string) ([]string, error) {
	out, err := m.run(ctx, queryTimeout, "registry", name)
	if err != nil {
		return nil, err
	}
	var backends []string
	for _, f := range strings.Fields(string(out)) {
		if strings.Contains(f, ":") && !strings.HasPrefix(f, "asdf:") && !slices.Contains(backends, f) {
			backends = append(backends, f)
		}
	}
	return backends, nil
}

// run runs mise in the root. The env keeps the global tools of the user
// out: the global config is an empty file in the root.
func (m *Mise) run(ctx context.Context, timeout time.Duration, args ...string) ([]byte, error) {
	if err := m.ensureRoot(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, m.path, args...)
	cmd.Dir = m.root
	cmd.Env = append(slices.Clone(m.env),
		"MISE_TRUSTED_CONFIG_PATHS="+m.root,
		"MISE_YES=1",
		"MISE_QUIET=1",
		"MISE_GLOBAL_CONFIG_FILE="+filepath.Join(m.root, "global.toml"),
		"MISE_CEILING_PATHS="+filepath.Dir(m.root),
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	m.log.Debug("mise", "args", args)
	if err := cmd.Run(); err != nil {
		line, _, _ := strings.Cut(strings.TrimSpace(stderr.String()), "\n")
		if line != "" {
			return nil, fmt.Errorf("mise %s: %w: %s", args[0], err, line)
		}
		return nil, fmt.Errorf("mise %s: %w", args[0], err)
	}
	return stdout.Bytes(), nil
}

func (m *Mise) ensureRoot() error {
	if err := os.MkdirAll(m.root, 0o700); err != nil {
		return fmt.Errorf("make %s: %w", m.root, err)
	}
	global := filepath.Join(m.root, "global.toml")
	if _, err := os.Stat(global); err == nil {
		return nil
	}
	return writeFile(global, nil, 0o600)
}

func rootDir(cacheDir string) string { return filepath.Join(cacheDir, "mise", "root") }

// download writes url to path through a temporary file. The file must
// match sum.
func download(ctx context.Context, client *http.Client, url, path, sum string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return fmt.Errorf("download %s: %w", url, err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("download %s: %w", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download %s: HTTP %s", url, resp.Status)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("make %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".mise.*")
	if err != nil {
		return fmt.Errorf("download %s: %w", url, err)
	}
	defer os.Remove(tmp.Name()) //nolint:errcheck // gone after the rename
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(tmp, h), resp.Body); err != nil {
		_ = tmp.Close() // the copy error wins
		return fmt.Errorf("download %s: %w", url, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("download %s: %w", url, err)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != sum {
		return fmt.Errorf("%w: %s gives %s, the pin is %s", ErrChecksum, url, got, sum)
	}
	if err := os.Chmod(tmp.Name(), 0o755); err != nil { //nolint:gosec // a program must run
		return fmt.Errorf("download %s: %w", url, err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("download %s: %w", url, err)
	}
	return nil
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func writeFile(path string, data []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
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
