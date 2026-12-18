package mcpauth

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestOpenStoreFileBackend(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "mcpauth")
	st, err := OpenStore(dir, StoreOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := st.Backend(); got != BackendFile {
		t.Fatalf("backend = %q, want file", got)
	}
	key, err := KeyFor("https://mcp.example/mcp")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	want := Record{
		Tool:   "example",
		Server: &Server{Resource: "https://mcp.example/mcp", Issuer: "https://mcp.example"},
		Client: &Registration{Kind: RegDCR, ID: "cid", Issuer: "https://mcp.example"},
		Token:  &Token{AccessToken: "access", RefreshToken: "refresh", ObtainedAt: now},
		Ended:  &Ended{At: now, Reason: "refused"},
	}
	if err := st.Save(key, want); err != nil {
		t.Fatal(err)
	}
	got, err := st.Load(key)
	if err != nil {
		t.Fatal(err)
	}
	if !recordsEqual(got, want) {
		t.Fatalf("Load = %+v, want %+v", got, want)
	}
	record := filepath.Join(dir, "oauth", keyHash(key)+".json")
	if st, err := os.Stat(record); err != nil || (runtime.GOOS != "windows" && st.Mode().Perm() != 0o600) {
		t.Fatalf("record %s: %v %v", record, st, err)
	}
	for _, d := range []string{dir, filepath.Join(dir, "oauth")} {
		st, err := os.Stat(d)
		if err != nil || !st.IsDir() || (runtime.GOOS != "windows" && st.Mode().Perm() != 0o700) {
			t.Fatalf("folder %s: %v %v", d, st, err)
		}
	}
	meta := readMeta(t, dir)
	if meta.Backend != BackendFile {
		t.Fatalf("store.json backend = %q, want file", meta.Backend)
	}
}

func TestOpenStoreKeychain(t *testing.T) {
	t.Parallel()
	bin := fakeSecurity(t)
	dir := filepath.Join(t.TempDir(), "mcpauth")
	st, err := OpenStore(dir, StoreOptions{Path: bin.Path(), GOOS: "darwin"})
	if err != nil {
		t.Fatal(err)
	}
	key, err := KeyFor("https://mcp.example/mcp")
	if err != nil {
		t.Fatal(err)
	}
	secret := "super-secret-token-value"
	if err := st.Save(key, Record{Tool: "example", Token: &Token{AccessToken: secret}}); err != nil {
		t.Fatal(err)
	}
	if got := st.Backend(); got != BackendKeychain {
		t.Fatalf("backend = %q, want keychain", got)
	}
	logData, err := os.ReadFile(filepath.Join(bin.Path(), "security.log"))
	if err != nil {
		t.Fatal(err)
	}
	log := string(logData)
	if strings.Contains(log, secret) {
		t.Fatalf("security argv log holds the secret: %s", log)
	}
	meta := readMeta(t, dir)
	if meta.Backend != BackendKeychain || meta.Service != "toolbed "+dir {
		t.Fatalf("store.json = %+v", meta)
	}
	got, err := st.Load(key)
	if err != nil {
		t.Fatal(err)
	}
	if got.Token == nil || got.Token.AccessToken != secret {
		t.Fatalf("Load = %+v", got)
	}
}

func TestOpenStoreSecretService(t *testing.T) {
	t.Parallel()
	t.Run("works", func(t *testing.T) {
		t.Parallel()
		bin := fakeSecretTool(t)
		dir := filepath.Join(t.TempDir(), "mcpauth")
		st, err := OpenStore(dir, StoreOptions{Path: bin.Path(), GOOS: "linux"})
		if err != nil {
			t.Fatal(err)
		}
		if err := st.SetEnv("tool", "TOKEN", "value"); err != nil {
			t.Fatal(err)
		}
		if got := st.Backend(); got != BackendSecretService {
			t.Fatalf("backend = %q, want secret-service", got)
		}
		v, err := st.Env("tool", "TOKEN")
		if err != nil || v != "value" {
			t.Fatalf("Env = %q, %v", v, err)
		}
	})
	t.Run("probe fails", func(t *testing.T) {
		t.Parallel()
		bin := fakeFails(t, "secret-tool")
		dir := filepath.Join(t.TempDir(), "mcpauth")
		st, err := OpenStore(dir, StoreOptions{Path: bin.Path(), GOOS: "linux"})
		if err != nil {
			t.Fatal(err)
		}
		if err := st.SetEnv("tool", "TOKEN", "value"); err != nil {
			t.Fatal(err)
		}
		if got := st.Backend(); got != BackendFile {
			t.Fatalf("backend = %q, want file", got)
		}
	})
}

func TestOpenStoreKeychainProbeFails(t *testing.T) {
	t.Parallel()
	bin := fakeFails(t, "security")
	dir := filepath.Join(t.TempDir(), "mcpauth")
	st, err := OpenStore(dir, StoreOptions{Path: bin.Path(), GOOS: "darwin"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetEnv("tool", "TOKEN", "value"); err != nil {
		t.Fatal(err)
	}
	if got := st.Backend(); got != BackendFile {
		t.Fatalf("backend = %q, want file", got)
	}
	if meta := readMeta(t, dir); meta.Backend != BackendFile {
		t.Fatalf("store.json backend = %q, want file", meta.Backend)
	}
}

func TestKeyFor(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		in      string
		want    string
		wantErr bool
	}{
		{"upper default port", "HTTPS://MCP.Linear.App:443/mcp/", "https://mcp.linear.app/mcp", false},
		{"user query fragment", "https://user@mcp.linear.app/mcp?x=1#f", "https://mcp.linear.app/mcp", false},
		{"http port", "http://h:8080/", "http://h:8080", false},
		{"ftp", "ftp://h", "", true},
		{"no scheme", "mcp.linear.app", "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := KeyFor(tc.in)
			if tc.wantErr {
				if !errors.Is(err, ErrName) {
					t.Fatalf("err = %v, want ErrName", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("KeyFor(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestAccountKey(t *testing.T) {
	t.Parallel()
	got, err := AccountKey("https://h/mcp", "c_12")
	if err != nil || got != "https://h/mcp#c_12" {
		t.Fatalf("AccountKey = %q, %v", got, err)
	}
	for _, bad := range []string{"", "bad account", strings.Repeat("a", 65)} {
		if _, err := AccountKey("https://h/mcp", bad); !errors.Is(err, ErrName) {
			t.Fatalf("AccountKey(%q) err = %v, want ErrName", bad, err)
		}
	}
}

func TestStoreKeyFiles(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "mcpauth")
	st, err := OpenStore(dir, StoreOptions{})
	if err != nil {
		t.Fatal(err)
	}
	key, err := AccountKey("https://h/mcp", "c_12")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(key, "#") || !strings.Contains(key, "/") {
		t.Fatalf("key %q lacks # or /", key)
	}
	sum := sha256.Sum256([]byte(key))
	h := fmt.Sprintf("%x", sum)[:32]
	if err := st.Save(key, Record{Tool: "tool", Server: &Server{Resource: "https://h/mcp"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "oauth", h+".json")); err != nil {
		t.Fatalf("oauth file: %v", err)
	}
	unlock, err := st.Lock(context.Background(), key)
	if err != nil {
		t.Fatal(err)
	}
	unlock()
	if _, err := os.Stat(filepath.Join(dir, "locks", h+".lock")); err != nil {
		t.Fatalf("lock file: %v", err)
	}
	logins, err := st.Logins()
	if err != nil {
		t.Fatal(err)
	}
	if len(logins) != 1 || logins[0].Key != key || logins[0].Tool != "tool" || logins[0].Resource != "https://h/mcp" {
		t.Fatalf("Logins = %+v", logins)
	}
}

func TestOpenStoreBackendGone(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "mcpauth")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(storeMeta{Version: 1, Backend: BackendKeychain, Service: "toolbed " + dir})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "store.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = OpenStore(dir, StoreOptions{})
	if !errors.Is(err, ErrBackend) {
		t.Fatalf("err = %v, want ErrBackend", err)
	}
	if err != nil && (!strings.Contains(err.Error(), "keychain") || !strings.Contains(err.Error(), "security")) {
		t.Fatalf("err = %v, want backend and program", err)
	}
}

func TestStoreEnvValues(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "mcpauth")
	st, err := OpenStore(dir, StoreOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetEnv("tool", "NAME", "value"); err != nil {
		t.Fatal(err)
	}
	if got, err := st.Env("tool", "NAME"); err != nil || got != "value" {
		t.Fatalf("Env = %q, %v", got, err)
	}
	names, err := st.EnvNames("tool")
	if err != nil || len(names) != 1 || names[0] != "NAME" {
		t.Fatalf("EnvNames = %v, %v", names, err)
	}
	if err := st.DeleteEnv("tool", "NAME"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Env("tool", "NAME"); !errors.Is(err, ErrNoValue) {
		t.Fatalf("Env after delete err = %v, want ErrNoValue", err)
	}
	if err := st.SetEnv("tool", "1BAD", "value"); !errors.Is(err, ErrName) {
		t.Fatalf("SetEnv bad name err = %v, want ErrName", err)
	}
	if _, err := st.Env("tool", "bad-name"); !errors.Is(err, ErrName) {
		t.Fatalf("Env bad name err = %v, want ErrName", err)
	}
	scopedDir := filepath.Join(t.TempDir(), "mcpauth")
	scoped, err := OpenStore(scopedDir, StoreOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := scoped.SetEnv("@acme/tool", "TOKEN", "scoped"); err != nil {
		t.Fatal(err)
	}
	envDir := filepath.Join(scopedDir, "env")
	entries, err := os.ReadDir(envDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != url.PathEscape("@acme/tool") {
		t.Fatalf("env entries = %v", entries)
	}
	if _, err := os.Stat(filepath.Join(envDir, url.PathEscape("@acme/tool"), "TOKEN")); err != nil {
		t.Fatalf("scoped env file: %v", err)
	}
}

func TestStoreIndexHasNoSecret(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "mcpauth")
	st, err := OpenStore(dir, StoreOptions{})
	if err != nil {
		t.Fatal(err)
	}
	key, err := KeyFor("https://mcp.example/mcp")
	if err != nil {
		t.Fatal(err)
	}
	const (
		oauthSecret = "oauth-secret-value"
		envSecret   = "env-secret-value"
		appSecret   = "app-secret-value"
	)
	if err := st.Save(key, Record{Tool: "example", Server: &Server{Resource: "https://mcp.example/mcp"}, Token: &Token{AccessToken: oauthSecret}}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetEnv("example", "TOKEN", envSecret); err != nil {
		t.Fatal(err)
	}
	if err := st.SetAppSecret(key, appSecret); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "index.json"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, secret := range []string{oauthSecret, envSecret, appSecret} {
		if strings.Contains(text, secret) {
			t.Fatalf("index.json holds secret %q: %s", secret, text)
		}
	}
	for _, want := range []string{key, "example", "TOKEN"} {
		if !strings.Contains(text, want) {
			t.Fatalf("index.json lacks %q: %s", want, text)
		}
	}
}

func TestStoreLockSerializes(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "mcpauth")
	first, err := OpenStore(dir, StoreOptions{})
	if err != nil {
		t.Fatal(err)
	}
	second, err := OpenStore(dir, StoreOptions{})
	if err != nil {
		t.Fatal(err)
	}
	key, err := KeyFor("https://mcp.example/mcp")
	if err != nil {
		t.Fatal(err)
	}
	unlock1, err := first.Lock(context.Background(), key)
	if err != nil {
		t.Fatal(err)
	}
	type result struct {
		unlock func()
		err    error
	}
	done := make(chan result, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go func() {
		u, err := second.Lock(ctx, key)
		done <- result{u, err}
	}()
	select {
	case r := <-done:
		if r.unlock != nil {
			r.unlock()
		}
		t.Fatalf("second lock did not wait: %v", r.err)
	case <-time.After(150 * time.Millisecond):
	}
	unlock1()
	select {
	case r := <-done:
		if r.err != nil {
			t.Fatal(r.err)
		}
		r.unlock()
	case <-time.After(2 * time.Second):
		t.Fatal("second lock did not finish after release")
	}
}

func TestStoreDelete(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "mcpauth")
	st, err := OpenStore(dir, StoreOptions{})
	if err != nil {
		t.Fatal(err)
	}
	key, err := KeyFor("https://a.example/mcp")
	if err != nil {
		t.Fatal(err)
	}
	other, err := KeyFor("https://b.example/mcp")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Save(key, Record{Tool: "a"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetAppSecret(key, "secret"); err != nil {
		t.Fatal(err)
	}
	if err := st.Save(other, Record{Tool: "b"}); err != nil {
		t.Fatal(err)
	}
	if err := st.Delete(key); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Load(key); !errors.Is(err, ErrNoRecord) {
		t.Fatalf("Load err = %v, want ErrNoRecord", err)
	}
	if _, err := st.AppSecret(key); !errors.Is(err, ErrNoValue) {
		t.Fatalf("AppSecret err = %v, want ErrNoValue", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "app", keyHash(key))); !os.IsNotExist(err) {
		t.Fatalf("app secret file still there: %v", err)
	}
	logins, err := st.Logins()
	if err != nil {
		t.Fatal(err)
	}
	if len(logins) != 1 || logins[0].Key != other {
		t.Fatalf("Logins = %+v", logins)
	}
	if err := st.Delete(key); err != nil {
		t.Fatalf("second Delete: %v", err)
	}
}

func readMeta(t *testing.T, dir string) storeMeta {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "store.json"))
	if err != nil {
		t.Fatal(err)
	}
	var meta storeMeta
	if err := json.Unmarshal(data, &meta); err != nil {
		t.Fatal(err)
	}
	return meta
}

func recordsEqual(a, b Record) bool {
	aj, _ := json.Marshal(a)
	bj, _ := json.Marshal(b)
	return string(aj) == string(bj)
}
