package mcpauth

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// vault keeps values by account name. It has three implementations that
// use a real backend; it is not for mocks.
type vault interface {
	get(key string) (string, error)
	set(key, value string) error
	del(key string) error
}

type keychain struct {
	bin     string
	service string
}

type secretService struct {
	bin     string
	service string
}

type fileVault struct {
	dir string
}

// commandTimeout is the limit of one backend command.
const commandTimeout = 10 * time.Second

// run executes one backend program with a timeout and gives its output and
// exit code. A nonzero exit is not an error.
func run(bin, stdin string, args ...string) (string, string, int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	err := cmd.Run()
	if err == nil {
		return out.String(), errBuf.String(), 0, nil
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if ctx.Err() != nil {
			return out.String(), errBuf.String(), -1, ctx.Err()
		}
		return out.String(), errBuf.String(), ee.ExitCode(), nil
	}
	return out.String(), errBuf.String(), -1, err
}

func trimLine(s string) string {
	s = strings.TrimSuffix(s, "\n")
	return strings.TrimSuffix(s, "\r")
}

func isMissing(code int, stderr string) bool {
	return code == 44 || strings.Contains(stderr, "could not be found")
}

func (k keychain) get(account string) (string, error) {
	out, stderr, code, err := run(k.bin, "", "find-generic-password", "-s", k.service, "-a", account, "-w")
	if err != nil {
		return "", fmt.Errorf("run security: %w", err)
	}
	if isMissing(code, stderr) {
		return "", ErrNoRecord
	}
	if code != 0 {
		return "", fmt.Errorf("security find-generic-password %s: %s", account, strings.TrimSpace(stderr))
	}
	return trimLine(out), nil
}

func (k keychain) set(account, value string) error {
	line := fmt.Sprintf("add-generic-password -U -s %s -a %s -w %s\n", k.service, account, value)
	_, stderr, code, err := run(k.bin, line, "-i")
	if err != nil {
		return fmt.Errorf("run security: %w", err)
	}
	if code != 0 {
		return fmt.Errorf("security add-generic-password %s: %s", account, strings.TrimSpace(stderr))
	}
	return nil
}

func (k keychain) del(account string) error {
	_, stderr, code, err := run(k.bin, "", "delete-generic-password", "-s", k.service, "-a", account)
	if err != nil {
		return fmt.Errorf("run security: %w", err)
	}
	if code == 0 || isMissing(code, stderr) {
		return nil
	}
	return fmt.Errorf("security delete-generic-password %s: %s", account, strings.TrimSpace(stderr))
}

func (k secretService) get(account string) (string, error) {
	out, stderr, code, err := run(k.bin, "", "lookup", "service", k.service, "account", account)
	if err != nil {
		return "", fmt.Errorf("run secret-tool: %w", err)
	}
	if code == 1 {
		return "", ErrNoRecord
	}
	if code != 0 {
		return "", fmt.Errorf("secret-tool lookup %s: %s", account, strings.TrimSpace(stderr))
	}
	return trimLine(out), nil
}

func (k secretService) set(account, value string) error {
	_, stderr, code, err := run(k.bin, value, "store", "--label="+k.service, "service", k.service, "account", account)
	if err != nil {
		return fmt.Errorf("run secret-tool: %w", err)
	}
	if code != 0 {
		return fmt.Errorf("secret-tool store %s: %s", account, strings.TrimSpace(stderr))
	}
	return nil
}

func (k secretService) del(account string) error {
	_, stderr, code, err := run(k.bin, "", "clear", "service", k.service, "account", account)
	if err != nil {
		return fmt.Errorf("run secret-tool: %w", err)
	}
	if code == 0 || code == 1 {
		return nil
	}
	return fmt.Errorf("secret-tool clear %s: %s", account, strings.TrimSpace(stderr))
}

func (v fileVault) path(account string) (string, error) {
	switch {
	case strings.HasPrefix(account, "oauth:"):
		return filepath.Join(v.dir, "oauth", keyHash(strings.TrimPrefix(account, "oauth:"))+".json"), nil
	case strings.HasPrefix(account, "app:"):
		return filepath.Join(v.dir, "app", keyHash(strings.TrimPrefix(account, "app:"))), nil
	case strings.HasPrefix(account, "env:"):
		rest := strings.TrimPrefix(account, "env:")
		tool, name, ok := strings.Cut(rest, ":")
		if !ok {
			return "", fmt.Errorf("%w: account %q", ErrName, account)
		}
		return filepath.Join(v.dir, "env", url.PathEscape(tool), name), nil
	default:
		return "", fmt.Errorf("%w: account %q", ErrName, account)
	}
}

func (v fileVault) get(account string) (string, error) {
	p, err := v.path(account)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return "", ErrNoRecord
	}
	if err != nil {
		return "", fmt.Errorf("read %s: %w", p, err)
	}
	return string(data), nil
}

func (v fileVault) set(account, value string) error {
	p, err := v.path(account)
	if err != nil {
		return err
	}
	return writeFileAtomic(p, []byte(value))
}

func (v fileVault) del(account string) error {
	p, err := v.path(account)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove %s: %w", p, err)
	}
	return nil
}

// writeFileAtomic writes data through a temporary file in the same folder
// and a rename. The folder has mode 0700 and the file 0600.
func writeFileAtomic(path string, data []byte) error {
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
	if err := tmp.Chmod(0o600); err != nil {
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
