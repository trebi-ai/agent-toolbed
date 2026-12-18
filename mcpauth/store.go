// Package mcpauth is the login store, the OAuth client, and the stdio
// bridge for MCP servers. The store keeps OAuth logins of remote servers,
// environment tokens of local servers, and the secret of an own app. It
// uses the keychain on macOS, the Secret Service on Linux, and files with
// mode 0600 in the toolbed home when neither is present.
package mcpauth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/trebi-ai/agent-toolbed/internal/filelock"
)

// Backend is the place where the store keeps values.
type Backend string

// StoreOptions configures OpenStore. Path is the PATH where the store finds
// security or secret-tool; an empty Path finds neither, so the backend is
// the file. GOOS empty is runtime.GOOS. Backend empty picks automatically.
type StoreOptions struct {
	Path    string
	GOOS    string
	Backend Backend
	Now     func() time.Time
}

// Store keeps the secrets of one toolbed home. Each login has its own
// lock; the index changes under one index lock.
type Store struct {
	dir   string
	meta  storeMeta
	vault vault
	now   func() time.Time
	mu    sync.Mutex
	held  map[string]*sync.Mutex
	opts  StoreOptions
}

type storeMeta struct {
	Version int     `json:"version"`
	Backend Backend `json:"backend"`
	Service string  `json:"service,omitempty"`
}

// LoginInfo is one login in the index, with no secret.
type LoginInfo struct {
	Key      string `json:"key"`
	Tool     string `json:"tool,omitempty"`
	Resource string `json:"resource,omitempty"`
}

// Backends of the store.
const (
	BackendKeychain      Backend = "keychain"
	BackendSecretService Backend = "secret-service"
	BackendFile          Backend = "file"
)

var (
	// ErrNoValue is a value that is not in the store.
	ErrNoValue = errors.New("mcpauth: no value")
	// ErrBackend is a store backend that is not on this machine.
	ErrBackend = errors.New("mcpauth: the store backend is not on this machine")
	// ErrName is a login key, tool, account, or env name with a bad form.
	ErrName = errors.New("mcpauth: invalid name")
)

// OpenStore opens the store of dir. A store.json in dir records the
// backend and service. Without it, the store picks the backend at the
// first write and records it.
func OpenStore(dir string, o StoreOptions) (*Store, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("mcpauth dir %s: %w", dir, err)
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	s := &Store{dir: abs, now: o.Now, held: map[string]*sync.Mutex{}, opts: o}
	path := filepath.Join(abs, "store.json")
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	var meta storeMeta
	if err := json.Unmarshal(data, &meta); err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	v, err := s.openFor(meta)
	if err != nil {
		return nil, err
	}
	s.meta = meta
	s.vault = v
	return s, nil
}

// Backend gives the backend of the store.
func (s *Store) Backend() Backend {
	if err := s.ensure(); err != nil {
		return s.meta.Backend
	}
	return s.meta.Backend
}

// Load reads the record of a login key.
func (s *Store) Load(key string) (Record, error) {
	if err := validateKey(key); err != nil {
		return Record{}, err
	}
	if err := s.ensure(); err != nil {
		return Record{}, err
	}
	v, err := s.vault.get("oauth:" + key)
	if err != nil {
		if errors.Is(err, ErrNoRecord) {
			return Record{}, ErrNoRecord
		}
		return Record{}, fmt.Errorf("load %s: %w", key, err)
	}
	var r Record
	if err := json.Unmarshal([]byte(v), &r); err != nil {
		return Record{}, fmt.Errorf("decode %s: %w", key, err)
	}
	return r, nil
}

// Save writes the record of a login key and its name in the index.
func (s *Store) Save(key string, r Record) error {
	if err := validateKey(key); err != nil {
		return err
	}
	if err := s.ensure(); err != nil {
		return err
	}
	b, err := json.Marshal(r)
	if err != nil {
		return fmt.Errorf("encode %s: %w", key, err)
	}
	if err := s.vault.set("oauth:"+key, string(b)); err != nil {
		return fmt.Errorf("save %s: %w", key, err)
	}
	return s.updateIndex(func(idx *index) error {
		if idx.OAuth == nil {
			idx.OAuth = map[string]oauthIndex{}
		}
		entry := oauthIndex{Tool: r.Tool}
		if r.Server != nil {
			entry.Resource = r.Server.Resource
		}
		idx.OAuth[key] = entry
		return nil
	})
}

// Delete removes the record of a login key, its app secret, and its index
// name. A missing record is no error.
func (s *Store) Delete(key string) error {
	if err := validateKey(key); err != nil {
		return err
	}
	if err := s.ensure(); err != nil {
		return err
	}
	var errs []error
	if err := s.vault.del("oauth:" + key); err != nil && !errors.Is(err, ErrNoRecord) {
		errs = append(errs, err)
	}
	if err := s.vault.del("app:" + key); err != nil && !errors.Is(err, ErrNoRecord) {
		errs = append(errs, err)
	}
	err := s.updateIndex(func(idx *index) error {
		delete(idx.OAuth, key)
		idx.App = removeString(idx.App, key)
		return nil
	})
	if err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// Logins gives each login in the index with its tool and resource, sorted
// by key. It reads no secret.
func (s *Store) Logins() ([]LoginInfo, error) {
	idx, err := readIndex(s.dir)
	if err != nil {
		return nil, err
	}
	out := make([]LoginInfo, 0, len(idx.OAuth))
	for key, entry := range idx.OAuth {
		out = append(out, LoginInfo{Key: key, Tool: entry.Tool, Resource: entry.Resource})
	}
	slices.SortFunc(out, func(a, b LoginInfo) int { return strings.Compare(a.Key, b.Key) })
	return out, nil
}

// Env reads the value of an environment token of a local server.
func (s *Store) Env(tool, name string) (string, error) {
	if err := validateTool(tool); err != nil {
		return "", err
	}
	if err := validateEnvName(name); err != nil {
		return "", err
	}
	if err := s.ensure(); err != nil {
		return "", err
	}
	v, err := s.vault.get("env:" + tool + ":" + name)
	if err != nil {
		if errors.Is(err, ErrNoRecord) {
			return "", ErrNoValue
		}
		return "", fmt.Errorf("env %s %s: %w", tool, name, err)
	}
	return v, nil
}

// SetEnv writes an environment token of a local server.
func (s *Store) SetEnv(tool, name, value string) error {
	if err := validateTool(tool); err != nil {
		return err
	}
	if err := validateEnvName(name); err != nil {
		return err
	}
	if err := s.ensure(); err != nil {
		return err
	}
	if err := s.vault.set("env:"+tool+":"+name, value); err != nil {
		return fmt.Errorf("set env %s %s: %w", tool, name, err)
	}
	return s.updateIndex(func(idx *index) error {
		if idx.Env == nil {
			idx.Env = map[string][]string{}
		}
		idx.Env[tool] = addString(idx.Env[tool], name)
		return nil
	})
}

// DeleteEnv removes an environment token of a local server.
func (s *Store) DeleteEnv(tool, name string) error {
	if err := validateTool(tool); err != nil {
		return err
	}
	if err := validateEnvName(name); err != nil {
		return err
	}
	if err := s.ensure(); err != nil {
		return err
	}
	if err := s.vault.del("env:" + tool + ":" + name); err != nil && !errors.Is(err, ErrNoRecord) {
		return fmt.Errorf("delete env %s %s: %w", tool, name, err)
	}
	return s.updateIndex(func(idx *index) error {
		names := removeString(idx.Env[tool], name)
		if len(names) == 0 {
			delete(idx.Env, tool)
		} else {
			idx.Env[tool] = names
		}
		return nil
	})
}

// EnvNames gives the names of the environment tokens of a tool from the
// index. It reads no value.
func (s *Store) EnvNames(tool string) ([]string, error) {
	if err := validateTool(tool); err != nil {
		return nil, err
	}
	idx, err := readIndex(s.dir)
	if err != nil {
		return nil, err
	}
	names := slices.Clone(idx.Env[tool])
	slices.Sort(names)
	return names, nil
}

// AppSecret reads the client secret of an own app.
func (s *Store) AppSecret(key string) (string, error) {
	if err := validateKey(key); err != nil {
		return "", err
	}
	if err := s.ensure(); err != nil {
		return "", err
	}
	v, err := s.vault.get("app:" + key)
	if err != nil {
		if errors.Is(err, ErrNoRecord) {
			return "", ErrNoValue
		}
		return "", fmt.Errorf("app secret %s: %w", key, err)
	}
	return v, nil
}

// SetAppSecret writes the client secret of an own app.
func (s *Store) SetAppSecret(key, secret string) error {
	if err := validateKey(key); err != nil {
		return err
	}
	if err := s.ensure(); err != nil {
		return err
	}
	if err := s.vault.set("app:"+key, secret); err != nil {
		return fmt.Errorf("set app secret %s: %w", key, err)
	}
	return s.updateIndex(func(idx *index) error {
		idx.App = addString(idx.App, key)
		return nil
	})
}

// Lock takes the lock of one login. The caller reads the store again after
// the lock and calls the func to release it.
func (s *Store) Lock(ctx context.Context, key string) (func(), error) {
	if err := validateKey(key); err != nil {
		return nil, err
	}
	s.mu.Lock()
	m := s.held[key]
	if m == nil {
		m = &sync.Mutex{}
		s.held[key] = m
	}
	s.mu.Unlock()
	m.Lock()
	l, err := filelock.Acquire(ctx, filepath.Join(s.dir, "locks", keyHash(key)+".lock"))
	if err != nil {
		m.Unlock()
		return nil, err
	}
	return func() {
		_ = l.Release() // nothing to report after the change
		m.Unlock()
	}, nil
}

// openFor opens the vault of a recorded backend. A missing program is
// ErrBackend and names the backend and the program.
func (s *Store) openFor(meta storeMeta) (vault, error) {
	service := meta.Service
	if service == "" {
		service = "toolbed " + s.dir
	}
	switch meta.Backend {
	case BackendFile:
		return fileVault{dir: s.dir}, nil
	case BackendKeychain:
		bin := s.find("security")
		if bin == "" {
			return nil, fmt.Errorf("%w: backend %s needs security", ErrBackend, BackendKeychain)
		}
		return keychain{bin: bin, service: service}, nil
	case BackendSecretService:
		bin := s.find("secret-tool")
		if bin == "" {
			return nil, fmt.Errorf("%w: backend %s needs secret-tool", ErrBackend, BackendSecretService)
		}
		return secretService{bin: bin, service: service}, nil
	default:
		return nil, fmt.Errorf("%w: unknown backend %q", ErrBackend, meta.Backend)
	}
}

// find gives the path of a program on the configured PATH, or an empty
// string when it is not there.
func (s *Store) find(name string) string {
	for _, dir := range filepath.SplitList(s.opts.Path) {
		if dir == "" {
			continue
		}
		candidate := filepath.Join(dir, name)
		info, err := os.Stat(candidate)
		if err != nil || info.IsDir() {
			continue
		}
		if runtime.GOOS != "windows" && info.Mode().Perm()&0o111 == 0 {
			continue
		}
		return candidate
	}
	return ""
}

// resolve picks the backend of a store with no store.json. It probes the
// keychain or Secret Service before it uses one, and falls back to files.
func (s *Store) resolve() (storeMeta, vault, error) {
	goos := s.opts.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	service := "toolbed " + s.dir
	fileMeta := storeMeta{Version: 1, Backend: BackendFile}
	fileBackend := fileVault{dir: s.dir}
	switch s.opts.Backend {
	case "":
	case BackendFile:
		return fileMeta, fileBackend, nil
	case BackendKeychain:
		if meta, v, ok := s.tryKeychain(service); ok {
			return meta, v, nil
		}
		return fileMeta, fileBackend, nil
	case BackendSecretService:
		if meta, v, ok := s.trySecretService(service); ok {
			return meta, v, nil
		}
		return fileMeta, fileBackend, nil
	default:
		return storeMeta{}, nil, fmt.Errorf("%w: unknown backend %q", ErrBackend, s.opts.Backend)
	}
	if goos == "darwin" {
		if meta, v, ok := s.tryKeychain(service); ok {
			return meta, v, nil
		}
	}
	if goos == "linux" {
		if meta, v, ok := s.trySecretService(service); ok {
			return meta, v, nil
		}
	}
	return fileMeta, fileBackend, nil
}

func (s *Store) tryKeychain(service string) (storeMeta, vault, bool) {
	bin := s.find("security")
	if bin == "" {
		return storeMeta{}, nil, false
	}
	v := keychain{bin: bin, service: service}
	if !s.probe(v) {
		return storeMeta{}, nil, false
	}
	return storeMeta{Version: 1, Backend: BackendKeychain, Service: service}, v, true
}

func (s *Store) trySecretService(service string) (storeMeta, vault, bool) {
	bin := s.find("secret-tool")
	if bin == "" {
		return storeMeta{}, nil, false
	}
	v := secretService{bin: bin, service: service}
	if !s.probe(v) {
		return storeMeta{}, nil, false
	}
	return storeMeta{Version: 1, Backend: BackendSecretService, Service: service}, v, true
}

func (s *Store) probe(v vault) bool {
	const account = "probe"
	value := fmt.Sprintf("probe-%d", s.now().UnixNano())
	if err := v.set(account, value); err != nil {
		return false
	}
	got, err := v.get(account)
	if err != nil || got != value {
		_ = v.del(account) // the probe failed
		return false
	}
	return v.del(account) == nil
}

// ensure resolves the backend and writes store.json once.
func (s *Store) ensure() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.vault != nil {
		return nil
	}
	meta, v, err := s.resolve()
	if err != nil {
		return err
	}
	b, err := json.Marshal(meta)
	if err != nil {
		return fmt.Errorf("encode store.json: %w", err)
	}
	path := filepath.Join(s.dir, "store.json")
	if err := writeFileAtomic(path, b); err != nil {
		return err
	}
	s.meta = meta
	s.vault = v
	return nil
}

// updateIndex changes index.json under the index lock.
func (s *Store) updateIndex(fn func(*index) error) error {
	l, err := filelock.Acquire(context.Background(), filepath.Join(s.dir, "locks", "index.lock"))
	if err != nil {
		return err
	}
	defer func() { _ = l.Release() }() // the index change is done
	idx, err := readIndex(s.dir)
	if err != nil {
		return err
	}
	if err := fn(&idx); err != nil {
		return err
	}
	return writeIndex(s.dir, idx)
}
