package manager

import (
	"cmp"
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// Registry holds the manager files: the built-in files, then the files of
// the user. A user file replaces the built-in file with the same name.
type Registry struct {
	files []File
}

const detectTimeout = 3 * time.Second

//go:embed builtin/*.yaml
var builtin embed.FS

// Builtin gives the built-in manager files.
func Builtin() fs.FS {
	sub, _ := fs.Sub(builtin, "builtin") // fs.Sub fails only for a bad name
	return sub
}

// Load reads the *.yaml files at the root of builtinFS (nil is Builtin),
// then the *.yaml files of userDir. A missing userDir has no files. A user
// file that does not parse stays out: then Load gives the registry of the
// other files together with an error that names each bad file.
func Load(builtinFS fs.FS, userDir string) (*Registry, error) {
	if builtinFS == nil {
		builtinFS = Builtin()
	}
	r := &Registry{}
	if errs := r.read(builtinFS, "built-in "); len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	var bad error
	if userDir != "" {
		if _, err := os.Stat(userDir); err == nil {
			bad = errors.Join(r.read(os.DirFS(userDir), userDir+string(filepath.Separator))...)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("read %s: %w", userDir, err)
		}
	}
	r.sort()
	return r, bad
}

// Files gives the files in the order of the owner lookup: language
// managers, then version managers, then system managers.
func (r *Registry) Files() []File { return r.files }

// Detect gives the managers of this system that are present: their vars
// resolve and detect exits 0. A manager that fails is absent, not an error.
func (r *Registry) Detect(ctx context.Context, env Env) ([]*Manager, error) {
	found := make([]*Manager, len(r.files))
	var wg sync.WaitGroup
	for i, f := range r.files {
		if !f.on(env.GOOS) {
			continue
		}
		wg.Go(func() { found[i] = detect(ctx, f, env) })
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("detect managers: %w", err)
	}
	var out []*Manager
	for _, m := range found {
		if m != nil {
			out = append(out, m)
		}
	}
	return out, nil
}

// read adds the files of fsys. It gives one error for each file that it
// cannot read or parse, and adds the other files.
func (r *Registry) read(fsys fs.FS, label string) []error {
	names, err := fs.Glob(fsys, "*.yaml")
	if err != nil {
		return []error{fmt.Errorf("read %smanager files: %w", label, err)}
	}
	var errs []error
	for _, n := range names {
		data, err := fs.ReadFile(fsys, n)
		if err != nil {
			errs = append(errs, fmt.Errorf("read %s%s: %w", label, n, err))
			continue
		}
		f, err := ParseFile(data)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s%s: %w", label, n, err))
			continue
		}
		r.files = slices.DeleteFunc(r.files, func(o File) bool { return o.Name == f.Name })
		r.files = append(r.files, f)
	}
	return errs
}

func (r *Registry) sort() {
	slices.SortStableFunc(r.files, func(a, b File) int {
		return cmp.Or(cmp.Compare(kindRank(a.Kind), kindRank(b.Kind)), cmp.Compare(a.Name, b.Name))
	})
}

// OwnerOf follows the link chain of path, from the real path back to path.
// At each step, the owner path templates of each manager match in order; the
// first match wins. With no match, the owner command of each system manager
// runs. ok is false for a copy with no owner.
func OwnerOf(ctx context.Context, ms []*Manager, path string) (Package, bool, error) {
	steps := linkChain(path)
	for i := len(steps) - 1; i >= 0; i-- {
		for _, m := range ms {
			if pk, ok := m.matchPath(ctx, path, steps[i]); ok {
				return pk, true, nil
			}
		}
	}
	for _, m := range ms {
		if m.file.Owner.Cmd == "" {
			continue
		}
		pk, ok, err := m.ownerCmd(ctx, path, steps[len(steps)-1])
		if err != nil || ok {
			return pk, ok, err
		}
	}
	return Package{}, false, nil
}

// detect resolves the vars of f and runs its detect command.
func detect(ctx context.Context, f File, env Env) *Manager {
	vars, ok := resolveVars(ctx, f, env)
	if !ok {
		return nil
	}
	if !present(ctx, f.Detect, env, vars) {
		return nil
	}
	m := &Manager{file: f, vars: vars, env: env}
	for _, p := range f.Owner.Path {
		re, err := template(p).pattern(vars, env.GOOS == "windows")
		if err != nil {
			return nil
		}
		m.owners = append(m.owners, re)
	}
	return m
}

// present runs the detect command, or checks that the detect file exists.
func present(ctx context.Context, d Detect, env Env, vars map[string]string) bool {
	if d.File != "" {
		p, err := template(d.File).expand(vars)
		if err != nil {
			return false
		}
		_, err = os.Stat(p)
		return err == nil
	}
	argv, err := template(d.Cmd).argv(vars)
	if err != nil {
		return false
	}
	_, err = env.run(ctx, detectTimeout, argv)
	return err == nil
}

// resolveVars gives the value of each var, and home. A var can use another
// var. A var with no value makes the manager absent.
func resolveVars(ctx context.Context, f File, env Env) (map[string]string, bool) {
	vals := map[string]string{}
	if env.Home != "" {
		vals["home"] = env.Home
	}
	todo := make([]string, 0, len(f.Vars))
	for n := range f.Vars {
		todo = append(todo, n)
	}
	slices.Sort(todo)
	for len(todo) > 0 {
		next := todo[:0:0]
		for _, n := range todo {
			if !ready(f.Vars[n], vals) {
				next = append(next, n)
				continue
			}
			v, ok := resolveVar(ctx, f.Vars[n], env, vals)
			if !ok {
				return nil, false
			}
			vals[n] = v
		}
		if len(next) == len(todo) {
			return nil, false // a cycle or a missing var
		}
		todo = next
	}
	return vals, true
}

// ready is true when each placeholder of v has a value.
func ready(v Var, vals map[string]string) bool {
	for _, t := range []string{v.Cmd, v.Default} {
		for _, p := range template(t).placeholders() {
			if _, ok := vals[p]; !ok {
				return false
			}
		}
	}
	return true
}

func resolveVar(ctx context.Context, v Var, env Env, vals map[string]string) (string, bool) {
	if v.Cmd != "" {
		if argv, err := template(v.Cmd).argv(vals); err == nil {
			if out, err := env.run(ctx, detectTimeout, argv); err == nil {
				if s := firstLine(out); s != "" {
					return s, true
				}
			}
		}
		if v.Default == "" {
			return "", false
		}
	}
	if v.Env != "" {
		if s := env.getenv(v.Env); s != "" {
			return s, true
		}
	}
	if v.Default == "" {
		return "", false
	}
	s, err := template(v.Default).expand(vals)
	return s, err == nil
}

func firstLine(b []byte) string {
	s, _, _ := strings.Cut(strings.TrimSpace(string(b)), "\n")
	return strings.TrimSpace(s)
}

func kindRank(k Kind) int {
	return slices.Index([]Kind{KindLanguage, KindVersion, KindSystem}, k)
}
