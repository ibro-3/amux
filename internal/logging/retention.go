package logging

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// PrunePolicy controls session-log pruning.
type PrunePolicy struct {
	// KeepSessions bounds how many inactive session directories remain.
	KeepSessions int
	// KeepBytes bounds the total size of all session directories,
	// including active ones (which are never removed).
	KeepBytes int64
	// Active session names are never removed.
	Active map[string]bool
}

type pruneCandidate struct {
	dir  string
	size int64
	used time.Time
}

// Prune deletes the oldest inactive session directories under root until the
// policy is satisfied, and returns the removed directories.
func Prune(root string, p PrunePolicy) ([]string, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("logging: prune: %w", err)
	}

	var total int64
	var inactive []pruneCandidate
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dir := filepath.Join(root, e.Name())
		size, used, err := dirUsage(dir)
		if err != nil {
			return nil, err
		}
		total += size
		if p.Active[e.Name()] {
			continue
		}
		inactive = append(inactive, pruneCandidate{dir: dir, size: size, used: used})
	}

	sort.Slice(inactive, func(i, j int) bool { return inactive[i].used.Before(inactive[j].used) })

	var removed []string
	for _, c := range inactive {
		remaining := len(inactive) - len(removed)
		if remaining <= p.KeepSessions && total <= p.KeepBytes {
			break
		}
		if err := os.RemoveAll(c.dir); err != nil {
			return removed, fmt.Errorf("logging: prune %s: %w", c.dir, err)
		}
		total -= c.size
		removed = append(removed, c.dir)
	}
	return removed, nil
}

// dirUsage returns a directory's total file size and its most recent file
// modification time.
func dirUsage(dir string) (size int64, used time.Time, err error) {
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		size += info.Size()
		if info.ModTime().After(used) {
			used = info.ModTime()
		}
		return nil
	})
	if err != nil {
		return 0, time.Time{}, fmt.Errorf("logging: usage %s: %w", dir, err)
	}
	return size, used, nil
}
