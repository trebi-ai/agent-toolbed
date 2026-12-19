// Package toolbed is the ledger of the tools that the agents of one machine
// use. It reads the package managers of the machine, keeps a config with
// layers and a lock of versions and sources, and tells where each command
// comes from. It is not a package manager.
package toolbed

import (
	"fmt"
	"os"
	"path/filepath"
)

// Home owns every path under the home folder.
type Home struct {
	dir string
}

const (
	// EnvHome overrides the default home.
	EnvHome = "TOOLBED_HOME"
	// EnvReadOnly set to a value that is not empty refuses each command that writes.
	EnvReadOnly = "TOOLBED_READ_ONLY"
)

// DefaultDir gives env when it is not empty, else <userHome>/.toolbed.
// The caller reads the env var once.
func DefaultDir(userHome, env string) string {
	if env != "" {
		return env
	}
	return filepath.Join(userHome, ".toolbed")
}

func NewHome(dir string) Home { return Home{dir: dir} }

func (h Home) Dir() string      { return h.dir }
func (h Home) Config() string   { return filepath.Join(h.dir, "toolbed.yaml") }
func (h Home) Lock() string     { return filepath.Join(h.dir, "toolbed.lock") }
func (h Home) Managers() string { return filepath.Join(h.dir, "managers") }
func (h Home) Layers() string   { return filepath.Join(h.dir, "layers") }
func (h Home) Sets() string     { return filepath.Join(h.dir, "sets") }
func (h Home) SetDir(name string) string {
	return filepath.Join(h.dir, "sets", name)
}
func (h Home) Bin() string     { return filepath.Join(h.dir, "bin") }
func (h Home) Backups() string { return filepath.Join(h.dir, "backups") }
func (h Home) Cache() string   { return filepath.Join(h.dir, "cache") }

// MCPAuth is the folder of the login store for MCP servers.
func (h Home) MCPAuth() string { return filepath.Join(h.dir, "mcpauth") }

// Placed is the record of the entries that the tool writes outside the home.
func (h Home) Placed() string { return filepath.Join(h.dir, "cache", "placed.json") }

// Skills is the one copy of each skill.
func (h Home) Skills() string { return filepath.Join(h.dir, "skills") }

// Instructions is the one copy of the global instructions. Ensure makes no
// folder there; the first write makes it.
func (h Home) Instructions() string { return filepath.Join(h.dir, "instructions", "AGENTS.md") }

// Views is the folder of the views for strict PATHs.
func (h Home) Views() string { return filepath.Join(h.dir, "cache", "views") }

// Machine is the file of the facts of this machine only.
func (h Home) Machine() string { return filepath.Join(h.dir, "cache", "machine.json") }

// Ensure makes the home and its folders with mode 0700.
func (h Home) Ensure() error {
	for _, d := range []string{h.dir, h.Managers(), h.Layers(), h.Bin(), h.Backups(), h.Cache(), h.Skills()} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return fmt.Errorf("make %s: %w", d, err)
		}
	}
	return nil
}
