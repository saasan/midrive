// Package names decides unique display names for the entries of one directory.
package names

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type Item struct {
	ID        string
	Name      string
	CreatedAt time.Time
}

// Assign maps each item ID to its display name. Folders and files share one namespace.
func Assign(items []Item) map[string]string {
	sorted := slices.Clone(items)
	slices.SortFunc(sorted, func(a, b Item) int {
		if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})

	// Every item's own name is reserved up front so that an older duplicate's
	// suffix never takes the name a newer item really has.
	reserved := make(map[string]bool, len(sorted))
	for _, it := range sorted {
		reserved[displayName(it.Name)] = true
	}

	assigned := make(map[string]string, len(sorted))
	taken := make(map[string]bool, len(sorted))
	for _, it := range sorted {
		name := displayName(it.Name)
		for n := 2; taken[name]; n++ {
			name = suffixed(displayName(it.Name), n)
			for reserved[name] {
				n++
				name = suffixed(displayName(it.Name), n)
			}
		}
		taken[name] = true
		assigned[it.ID] = name
	}
	return assigned
}

func displayName(name string) string {
	return strings.ReplaceAll(name, "/", "／")
}

func suffixed(name string, n int) string {
	ext := filepath.Ext(name)
	return fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(name, ext), n, ext)
}
