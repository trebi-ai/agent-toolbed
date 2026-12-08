package toolbed

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

// ViewMaxAge is the time after its last use that a view is old.
const ViewMaxAge = 7 * 24 * time.Hour

// View makes a folder that holds only the commands of the tools in needs:
// a link for each command with a copy, else a stub. The folder is
// <cache>/views/<12 hex of the sha256 of the sorted names>, so one set of
// names gets one folder again. A strict PATH puts it in place of
// <home>/bin. The tools must be declared, for example by a needs file in
// Options.Needs.
func (b *Bed) View(ctx context.Context, needs []string) (string, error) {
	names := slices.Clone(needs)
	slices.Sort(names)
	names = slices.Compact(names)
	sum := sha256.Sum256([]byte(strings.Join(names, "\n")))
	dir := filepath.Join(b.home.Views(), hex.EncodeToString(sum[:6]))
	ms, err := b.managers(ctx)
	if err != nil {
		return "", err
	}
	want := map[string]BinEntry{}
	for c, e := range b.wantBin(ctx, ms) {
		if slices.Contains(names, e.Tool) {
			want[c] = e
		}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("make %s: %w", dir, err)
	}
	view := NewBin(dir, b.self)
	have, err := view.Entries()
	if err != nil {
		return "", err
	}
	for _, e := range have {
		if _, ok := want[e.Command]; !ok {
			if err := view.Remove(e.Command); err != nil {
				return "", err
			}
		}
	}
	for _, c := range slices.Sorted(maps.Keys(want)) {
		if err := b.setViewEntry(view, want[c], have); err != nil {
			return "", err
		}
	}
	now := time.Now()
	if err := os.Chtimes(dir, now, now); err != nil {
		return "", fmt.Errorf("mark %s as used: %w", dir, err)
	}
	return dir, nil
}

// PruneViews removes each view that no call used for maxAge, and gives
// their paths. Doctor --fix calls it with ViewMaxAge. A product that does
// not run doctor calls it by itself.
func (b *Bed) PruneViews(maxAge time.Duration, now time.Time) ([]string, error) {
	old, err := b.oldViews(maxAge, now)
	if err != nil || b.dryRun {
		return old, err
	}
	for _, p := range old {
		if err := os.RemoveAll(p); err != nil {
			return nil, fmt.Errorf("remove %s: %w", p, err)
		}
	}
	return old, nil
}

func (b *Bed) oldViews(maxAge time.Duration, now time.Time) ([]string, error) {
	des, err := os.ReadDir(b.home.Views())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", b.home.Views(), err)
	}
	var out []string
	for _, de := range des {
		info, err := de.Info()
		if err != nil || !de.IsDir() || now.Sub(info.ModTime()) < maxAge {
			continue
		}
		out = append(out, filepath.Join(b.home.Views(), de.Name()))
	}
	return out, nil
}

// setViewEntry makes one entry of a view: a link to the copy, else a stub.
func (b *Bed) setViewEntry(view Bin, w BinEntry, have []BinEntry) error {
	i := slices.IndexFunc(have, func(e BinEntry) bool { return e.Command == w.Command })
	if w.Target != "" {
		if i >= 0 && have[i].Target == w.Target {
			return nil
		}
		return view.Link(w.Command, w.Target)
	}
	if runtime.GOOS == "windows" || (i >= 0 && have[i].Stub && have[i].Tool == w.Tool) {
		return nil
	}
	return view.Stub(w.Command, w.Tool)
}

// checkViews gives a note for the views that no call used for ViewMaxAge.
func (b *Bed) checkViews(_ context.Context) ([]Finding, error) {
	old, err := b.oldViews(ViewMaxAge, time.Now())
	if err != nil || len(old) == 0 {
		return nil, err
	}
	f := Finding{Level: LevelNote, Fix: b.name + " doctor --fix",
		Text: fmt.Sprintf("%d views not used for 7 days", len(old))}
	return []Finding{f.WithFix(func(context.Context) error {
		_, err := b.PruneViews(ViewMaxAge, time.Now())
		return err
	})}, nil
}
