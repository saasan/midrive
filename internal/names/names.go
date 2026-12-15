// Package names は一つのディレクトリ内の項目に重ならない表示名を付ける。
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

// Assign は項目の ID ごとの表示名を返す。フォルダとファイルは同じ名前空間を共有する。
func Assign(items []Item) map[string]string {
	sorted := slices.Clone(items)
	slices.SortFunc(sorted, func(a, b Item) int {
		if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})

	// 全項目の本来の名前を先に予約しておく。古い重複に付ける連番の名前が、
	// 新しい項目が本当に持っている名前を奪わないようにするため。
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
