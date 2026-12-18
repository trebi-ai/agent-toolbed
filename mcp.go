package toolbed

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/trebi-ai/agent-toolbed/harness"
	"github.com/trebi-ai/agent-toolbed/mcpauth"
)

// MCPKind is what an MCP server needs to run.
type MCPKind string

// The kinds of MCP server.
const (
	MCPStdio  MCPKind = "stdio"
	MCPOAuth  MCPKind = "oauth"
	MCPBearer MCPKind = "bearer"
	MCPHTTP   MCPKind = "http"
)

// MCPServer is one MCP server of a declared tool. Command and Args are
// what an app config runs. URL is the server address of a remote kind. Env
// holds names only.
type MCPServer struct {
	Tool      string       `json:"tool"`
	Name      string       `json:"name"`
	Kind      MCPKind      `json:"kind"`
	Command   string       `json:"command,omitempty"`
	Args      []string     `json:"args,omitempty"`
	URL       string       `json:"url,omitempty"`
	Env       []string     `json:"env,omitempty"`
	Harnesses []harness.ID `json:"harnesses,omitempty"`
	Layer     LayerName    `json:"layer"`
}

// MCPServersOptions limits MCPServers.
type MCPServersOptions struct {
	Tools []string
}

// MCPServers gives one server for each declared tool with an mcp part,
// from the user, include, and product layers, sorted by name.
func (b *Bed) MCPServers(_ context.Context, o MCPServersOptions) ([]MCPServer, error) {
	set := b.mcpSet()
	var names []string
	if len(o.Tools) == 0 {
		for _, d := range set.Tools() {
			if d.Spec.MCP != nil {
				names = append(names, d.Name)
			}
		}
	} else {
		for _, n := range o.Tools {
			d, ok := set.Lookup(n)
			if !ok || d.Spec.MCP == nil {
				return nil, fmt.Errorf("%w: %s has no mcp part", ErrNotFound, n)
			}
			if !slices.Contains(names, n) {
				names = append(names, n)
			}
		}
		slices.Sort(names)
	}
	out := make([]MCPServer, 0, len(names))
	for _, n := range names {
		d, _ := set.Lookup(n)
		out = append(out, b.mcpServer(d))
	}
	return out, nil
}

func (b *Bed) mcpSet() Set {
	var layers []Layer
	for _, l := range b.Set().Layers() {
		if l.Name == LayerRepo || l.Name == LayerNeeds {
			continue
		}
		layers = append(layers, l)
	}
	return Merge(layers...)
}

func (b *Bed) mcpServer(d Declared) MCPServer {
	s := d.Spec.MCP
	srv := MCPServer{
		Tool: d.Name, Name: d.Name, Env: slices.Clone(s.Env),
		Harnesses: slices.Clone(s.Harnesses), Layer: d.Layer,
	}
	if len(s.Command) > 0 {
		srv.Kind = MCPStdio
		if len(s.Env) > 0 {
			srv.Command = filepath.Join(b.home.Bin(), b.name)
			srv.Args = []string{"mcp", "exec", d.Name}
			return srv
		}
		first := s.Command[0]
		if _, ok := b.declaring(first); ok {
			first = filepath.Join(b.home.Bin(), first)
		}
		srv.Command = first
		srv.Args = slices.Clone(s.Command[1:])
		return srv
	}
	srv.URL = s.URL
	switch s.Auth {
	case MCPAuthOAuth:
		srv.Kind = MCPOAuth
		srv.Command = filepath.Join(b.home.Bin(), b.name)
		srv.Args = []string{"mcp", "connect", d.Name}
	case MCPAuthBearer:
		srv.Kind = MCPBearer
		srv.Command = filepath.Join(b.home.Bin(), b.name)
		srv.Args = []string{"mcp", "connect", d.Name}
	default:
		srv.Kind = MCPHTTP
	}
	return srv
}

// MCPExecOptions configures MCPExec.
type MCPExecOptions struct {
	Getenv func(string) string
}

// MCPExecPlan is the program, argv, and env of one local MCP server. Env
// holds NAME=value and is never printed or logged.
type MCPExecPlan struct {
	Path      string
	Argv      []string
	Env       []string `json:"-"`
	FromEnv   []string
	FromStore []string
}

// MCPExec resolves the command and fills the env names of a local MCP
// server. Getenv wins over the store. It never prints a value.
func (b *Bed) MCPExec(ctx context.Context, tool string, o MCPExecOptions) (MCPExecPlan, error) {
	d, ok := b.Set().Lookup(tool)
	if !ok || d.Spec.MCP == nil || len(d.Spec.MCP.Command) == 0 {
		return MCPExecPlan{}, fmt.Errorf("%w: %s has no mcp command", ErrNotFound, tool)
	}
	s := d.Spec.MCP
	path, ok := findMCPProgram(s.Command[0], b.home.Bin(), b.pathText())
	if !ok {
		return MCPExecPlan{}, fmt.Errorf("%w: %s", ErrCommandNotFound, s.Command[0])
	}
	plan := MCPExecPlan{Path: path, Argv: slices.Clone(s.Command)}
	var missing []string
	var store *mcpauth.Store
	var storeErr error
	for _, name := range s.Env {
		value := ""
		if o.Getenv != nil {
			value = o.Getenv(name)
		}
		if value != "" {
			plan.Env = append(plan.Env, name+"="+value)
			plan.FromEnv = append(plan.FromEnv, name)
			continue
		}
		if store == nil && storeErr == nil {
			store, storeErr = b.store()
		}
		if storeErr != nil {
			return MCPExecPlan{}, storeErr
		}
		v, err := store.Env(tool, name)
		if err == nil {
			plan.Env = append(plan.Env, name+"="+v)
			plan.FromStore = append(plan.FromStore, name)
			continue
		}
		if errors.Is(err, mcpauth.ErrNoValue) {
			missing = append(missing, name)
			continue
		}
		return MCPExecPlan{}, err
	}
	if len(missing) > 0 {
		return MCPExecPlan{}, fmt.Errorf("%w: %s has no value; run `%s login %s`",
			mcpauth.ErrNoValue, strings.Join(missing, ", "), b.name, tool)
	}
	return plan, nil
}

func findMCPProgram(name, bin, path string) (string, bool) {
	if filepath.IsAbs(name) || strings.ContainsRune(name, filepath.Separator) || strings.ContainsRune(name, '/') {
		return lookPath(name, path)
	}
	candidate := filepath.Join(bin, name)
	if st, err := os.Stat(candidate); err == nil && !st.IsDir() {
		return candidate, true
	}
	return lookPath(name, path)
}

// store opens the login store of the home once.
func (b *Bed) store() (*mcpauth.Store, error) {
	b.storeOnce.Do(func() {
		b.storeVal, b.storeErr = mcpauth.OpenStore(b.home.MCPAuth(), mcpauth.StoreOptions{
			Path: strings.Join(b.env.Path, string(os.PathListSeparator)),
			GOOS: b.platform.OS(),
		})
	})
	return b.storeVal, b.storeErr
}
