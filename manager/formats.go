package manager

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"path"
	"strings"
)

// parseWingetExport reads the file of `winget export`:
// Sources[].Packages[] with PackageIdentifier and Version.
func parseWingetExport(r io.Reader) ([]Package, error) {
	var doc struct {
		Sources []struct {
			Packages []struct {
				PackageIdentifier string
				Version           string
			}
		}
	}
	if err := json.NewDecoder(r).Decode(&doc); err != nil {
		return nil, fmt.Errorf("%w: winget export: %w", ErrInvalid, err)
	}
	var out []Package
	for _, s := range doc.Sources {
		for _, p := range s.Packages {
			if p.PackageIdentifier != "" {
				out = append(out, Package{Name: p.PackageIdentifier, Version: p.Version})
			}
		}
	}
	return out, nil
}

// parseScoopApps reads <name>/current/manifest.json under the apps folder
// of scoop, with no scoop process. It skips scoop itself and a broken app.
func parseScoopApps(fsys fs.FS) ([]Package, error) {
	des, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, fmt.Errorf("read scoop apps: %w", err)
	}
	var out []Package
	for _, de := range des {
		name := de.Name()
		if !de.IsDir() || name == "scoop" {
			continue
		}
		data, err := fs.ReadFile(fsys, path.Join(name, "current", "manifest.json"))
		var m struct {
			Version string `json:"version"`
		}
		if err == nil {
			err = json.Unmarshal(data, &m)
		}
		if err != nil || m.Version == "" {
			slog.Debug("scoop app skipped", "app", name, "err", err)
			continue
		}
		out = append(out, Package{Name: name, Version: m.Version})
	}
	return out, nil
}

// parsePipe reads name|version lines, as `choco list --limit-output`
// prints them. It skips empty lines.
func parsePipe(r io.Reader) ([]Package, error) {
	var out []Package
	sc := bufio.NewScanner(r)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		name, version, ok := strings.Cut(line, "|")
		if !ok || name == "" {
			return nil, fmt.Errorf("%w: line %d: %q: want name|version", ErrInvalid, n, line)
		}
		out = append(out, Package{Name: name, Version: version})
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read: %w", err)
	}
	return out, nil
}
