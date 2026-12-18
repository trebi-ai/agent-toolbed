package mcpauth

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

var (
	accountName = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	toolName    = regexp.MustCompile(`^(?:@[A-Za-z0-9][A-Za-z0-9._-]*/)?[A-Za-z0-9][A-Za-z0-9._@+-]*$`)
	envName     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

// KeyFor gives the canonical login key of a server URL. It lowercases the
// scheme and host, drops the default port, user info, query, and fragment,
// and trims one trailing slash from the path.
func KeyFor(serverURL string) (string, error) {
	u, err := url.Parse(serverURL)
	if err != nil {
		return "", fmt.Errorf("%w: %q", ErrName, serverURL)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" || u.Host == "" {
		return "", fmt.Errorf("%w: %q", ErrName, serverURL)
	}
	hostname := strings.ToLower(u.Hostname())
	if hostname == "" {
		return "", fmt.Errorf("%w: %q", ErrName, serverURL)
	}
	if strings.Contains(hostname, ":") {
		hostname = "[" + hostname + "]"
	}
	port := u.Port()
	if scheme == "https" && port == "443" || scheme == "http" && port == "80" {
		port = ""
	}
	host := hostname
	if port != "" {
		host += ":" + port
	}
	canonical := url.URL{Scheme: scheme, Host: host, Path: strings.TrimSuffix(u.Path, "/")}
	return canonical.String(), nil
}

// AccountKey gives the login key of a second account of one server. The
// account is a product connection id.
func AccountKey(serverURL, account string) (string, error) {
	key, err := KeyFor(serverURL)
	if err != nil {
		return "", err
	}
	if !accountName.MatchString(account) {
		return "", fmt.Errorf("%w: account %q", ErrName, account)
	}
	return key + "#" + account, nil
}

// keyHash is the short hash that names a login file and its lock.
func keyHash(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])[:32]
}

func validateKey(key string) error {
	if key == "" || strings.ContainsAny(key, "\x00\r\n") {
		return fmt.Errorf("%w: key %q", ErrName, key)
	}
	return nil
}

func validateTool(tool string) error {
	if !toolName.MatchString(tool) {
		return fmt.Errorf("%w: tool %q", ErrName, tool)
	}
	return nil
}

func validateEnvName(name string) error {
	if !envName.MatchString(name) {
		return fmt.Errorf("%w: env name %q", ErrName, name)
	}
	return nil
}
