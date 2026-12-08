package statepack

import (
	"context"
	_ "embed"
	"fmt"

	"go.yaml.in/yaml/v3"
)

// probeRunner runs a program and gives its exit code.
type probeRunner interface {
	Run(ctx context.Context, name string, args ...string) (exitCode int, err error)
}

// LoginHints knows the tools that keep a login outside their state folder.
type LoginHints struct {
	rows  map[string]loginRow
	probe probeRunner
	goos  string
}

// loginRow is one row of logins.yaml. Places maps a system to its store.
type loginRow struct {
	Command string                `yaml:"command"`
	Places  map[string]loginPlace `yaml:",inline"`
}

// loginPlace is the store of a login on one system. Service is the item
// that the probe looks for.
type loginPlace struct {
	Store   Store  `yaml:"store"`
	Service string `yaml:"service"`
}

//go:embed logins.yaml
var loginsYAML []byte

// NewLoginHints reads the embedded table. probe runs the check of a store;
// goos is the system of this machine. A nil probe checks nothing.
func NewLoginHints(probe probeRunner, goos string) (*LoginHints, error) {
	var rows map[string]loginRow
	if err := yaml.Unmarshal(loginsYAML, &rows); err != nil {
		return nil, fmt.Errorf("read logins.yaml: %w", err)
	}
	for tool, r := range rows {
		if r.Command == "" {
			return nil, fmt.Errorf("read logins.yaml: %s has no command", tool)
		}
	}
	return &LoginHints{rows: rows, probe: probe, goos: goos}, nil
}

// For gives the login of a tool, and false for a tool that the table does
// not know. On darwin it runs security find-generic-password -s <service>,
// which reads no secret and shows no prompt, and sets Found on exit code 0.
func (h *LoginHints) For(ctx context.Context, tool string) (Login, bool) {
	if h == nil {
		return Login{}, false
	}
	r, ok := h.rows[tool]
	if !ok {
		return Login{}, false
	}
	l := Login{Tool: tool, Command: r.Command}
	place, ok := r.Places[h.goos]
	if !ok {
		return l, true
	}
	l.Store = place.Store
	if h.goos == "darwin" && place.Store == StoreKeychain && place.Service != "" && h.probe != nil {
		code, err := h.probe.Run(ctx, "security", "find-generic-password", "-s", place.Service)
		l.Found = err == nil && code == 0
	}
	return l, true
}
