package manager

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// packages reads the packages from the output of a command.
func (p Parse) packages(out []byte, mgr string) ([]Package, error) {
	switch p.Format {
	case FormatJSON:
		return p.jsonPackages(out, mgr)
	case FormatRegex:
		return p.regexPackages(out, mgr)
	case FormatTable:
		return p.tablePackages(out, mgr), nil
	case FormatWingetExport:
		return withManager(parseWingetExport(bytes.NewReader(out)))(mgr)
	case FormatPipe:
		return withManager(parsePipe(bytes.NewReader(out)))(mgr)
	}
	return nil, fmt.Errorf("%w: parse format %q for command output", ErrInvalid, p.Format)
}

// withManager sets the manager of each package of a parse.
func withManager(pkgs []Package, err error) func(string) ([]Package, error) {
	return func(mgr string) ([]Package, error) {
		for i := range pkgs {
			pkgs[i].Manager = mgr
		}
		return pkgs, err
	}
}

func (p Parse) jsonPackages(out []byte, mgr string) ([]Package, error) {
	var root any
	if err := json.Unmarshal(out, &root); err != nil {
		return nil, fmt.Errorf("%w: %s output: %w", ErrInvalid, mgr, err)
	}
	type item struct {
		key string
		v   any
	}
	var items []item
	add := func(key string, v any) {
		if list, ok := v.([]any); ok {
			for _, e := range list {
				items = append(items, item{key, e})
			}
			return
		}
		items = append(items, item{key, v})
	}
	switch c := dig(root, p.Items).(type) {
	case map[string]any:
		keys := make([]string, 0, len(c))
		for k := range c {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			add(k, c[k])
		}
	case []any:
		for _, e := range c {
			items = append(items, item{"", e})
		}
	}
	var pkgs []Package
	for _, it := range items {
		pk := Package{Manager: mgr, Name: field(it.v, it.key, p.Name),
			Version: field(it.v, it.key, p.Version), Path: field(it.v, it.key, p.Path)}
		for _, u := range p.URLs {
			if s := field(it.v, it.key, u); s != "" && !slices.Contains(pk.URLs, s) {
				pk.URLs = append(pk.URLs, s)
			}
		}
		if pk.Name != "" {
			pkgs = append(pkgs, pk)
		}
	}
	return pkgs, nil
}

func (p Parse) regexPackages(out []byte, mgr string) ([]Package, error) {
	re, err := regexp.Compile(p.Pattern)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrInvalid, mgr, err)
	}
	var bin *regexp.Regexp
	if p.Bin != "" {
		if bin, err = regexp.Compile(p.Bin); err != nil {
			return nil, fmt.Errorf("%w: %s: %w", ErrInvalid, mgr, err)
		}
	}
	var pkgs []Package
	for _, l := range strings.Split(string(out), "\n") {
		l = strings.TrimRight(l, "\r")
		if pk, ok := matchPackage(re, l, mgr); ok {
			pkgs = append(pkgs, pk)
			continue
		}
		if bin != nil && len(pkgs) > 0 {
			if m := bin.FindStringSubmatch(l); m != nil {
				last := &pkgs[len(pkgs)-1]
				last.Bins = append(last.Bins, m[bin.SubexpIndex("bin")])
			}
		}
	}
	return pkgs, nil
}

// tablePackages reads a table with a title row. A column starts at its
// title; a line of dashes is skipped.
func (p Parse) tablePackages(out []byte, mgr string) []Package {
	lines := strings.Split(strings.ReplaceAll(string(out), "\r", ""), "\n")
	var head string
	var starts []int
	var titles []string
	var pkgs []Package
	for _, l := range lines {
		if strings.TrimSpace(l) == "" || strings.Trim(strings.TrimSpace(l), "-") == "" {
			continue
		}
		if head == "" {
			head = l
			for _, loc := range regexp.MustCompile(`\S+`).FindAllStringIndex(l, -1) {
				starts = append(starts, loc[0])
				titles = append(titles, l[loc[0]:loc[1]])
			}
			continue
		}
		cell := func(title string) string {
			for i, t := range titles {
				if t != title || starts[i] >= len(l) {
					continue
				}
				end := len(l)
				if i+1 < len(starts) && starts[i+1] < end {
					end = starts[i+1]
				}
				return strings.TrimSpace(l[starts[i]:end])
			}
			return ""
		}
		if n := cell(p.Name); n != "" {
			pkgs = append(pkgs, Package{Manager: mgr, Name: n, Version: cell(p.Version)})
		}
	}
	return pkgs
}

// searchPackages reads the output of a search for query. A regex with no
// name group names the package query. With no format, output means found.
func (p Parse) searchPackages(out []byte, mgr, query string) ([]Package, error) {
	var pkgs []Package
	switch p.Format {
	case "":
		if strings.TrimSpace(string(out)) != "" {
			pkgs = []Package{{Manager: mgr, Name: query}}
		}
	case FormatRegex:
		re, err := regexp.Compile(p.Pattern)
		if err != nil {
			return nil, fmt.Errorf("%w: %s: %w", ErrInvalid, mgr, err)
		}
		for _, l := range strings.Split(string(out), "\n") {
			m := re.FindStringSubmatch(strings.TrimRight(l, "\r"))
			if m == nil {
				continue
			}
			pk := Package{Manager: mgr, Name: query}
			if i := re.SubexpIndex("name"); i > 0 {
				pk.Name = m[i]
			}
			if i := re.SubexpIndex("version"); i > 0 {
				pk.Version = m[i]
			}
			pkgs = append(pkgs, pk)
		}
	default:
		var err error
		if pkgs, err = p.packages(out, mgr); err != nil {
			return nil, err
		}
	}
	pkgs = slices.DeleteFunc(pkgs, func(pk Package) bool { return !strings.EqualFold(pk.Name, query) })
	if len(pkgs) == 0 {
		return nil, nil
	}
	return pkgs, nil
}

// matchPackage reads one line with the groups name and version.
func matchPackage(re *regexp.Regexp, s, mgr string) (Package, bool) {
	m := re.FindStringSubmatch(s)
	if m == nil {
		return Package{}, false
	}
	pk := Package{Manager: mgr}
	if i := re.SubexpIndex("name"); i > 0 {
		pk.Name = m[i]
	}
	if i := re.SubexpIndex("version"); i > 0 {
		pk.Version = m[i]
	}
	return pk, pk.Name != ""
}

// dig follows a dot path in decoded JSON. A number picks an index.
func dig(v any, path string) any {
	if path == "" {
		return v
	}
	for _, part := range strings.Split(path, ".") {
		switch c := v.(type) {
		case map[string]any:
			v = c[part]
		case []any:
			i, err := strconv.Atoi(part)
			if err != nil || i < 0 || i >= len(c) {
				return nil
			}
			v = c[i]
		default:
			return nil
		}
	}
	return v
}

// field gives the text at a dot path of one item. "@key" is the map key.
func field(v any, key, path string) string {
	switch path {
	case "":
		return ""
	case "@key":
		return key
	}
	switch x := dig(v, path).(type) {
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	}
	return ""
}
