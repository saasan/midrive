package cache

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

// 取得中のファイルは tempPrefix で始まる名前に置く。一覧・容量計算の対象外にするため。
const tempPrefix = ".tmp-"

const maxOpenAttempts = 3

type ContentCache struct {
	dir      string
	maxBytes int64
	fetches  singleflight.Group
	evictMu  sync.Mutex
}

func NewContentCache(dir string, maxBytes int64) (*ContentCache, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), tempPrefix) {
			if err := os.Remove(filepath.Join(dir, e.Name())); err != nil {
				return nil, err
			}
		}
	}
	return &ContentCache{dir: dir, maxBytes: maxBytes}, nil
}

// Open はキャッシュ済みの中身を読み取り専用で返す。なければ fetch で取得する。
// 同じ ID への同時要求の fetch は1回にまとまる。fetch の ctx は呼び出し側のキャンセルを受け取らない。
// size が 0 以上なら、取得した中身の大きさが違うときはエラーにしてキャッシュに残さない。負なら確かめない。
func (c *ContentCache) Open(ctx context.Context, fileID string, size int64, fetch func(ctx context.Context, w io.Writer) error) (*os.File, error) {
	if fileID == "" || fileID == "." || fileID == ".." || strings.ContainsRune(fileID, '/') {
		return nil, fmt.Errorf("invalid file id %q", fileID)
	}
	path := filepath.Join(c.dir, fileID)
	for range maxOpenAttempts {
		if f, err := os.Open(path); err == nil {
			now := time.Now()
			_ = os.Chtimes(path, now, now)
			return f, nil
		} else if !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		// 取得は特定の呼び出し側のキャンセルから切り離す。最初の呼び出し側が
		// 中断されても、待っている他の呼び出し側の取得を巻き込まないため。
		ch := c.fetches.DoChan(fileID, func() (any, error) {
			return nil, c.store(context.WithoutCancel(ctx), fileID, size, fetch)
		})
		select {
		case res := <-ch:
			if res.Err != nil {
				return nil, res.Err
			}
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	// 取得直後に他の追加で追い出され続けた場合のみ。
	return nil, fmt.Errorf("cache entry %q evicted before it could be opened", fileID)
}

func (c *ContentCache) store(ctx context.Context, fileID string, size int64, fetch func(ctx context.Context, w io.Writer) error) error {
	tmp, err := os.CreateTemp(c.dir, tempPrefix)
	if err != nil {
		return err
	}
	if err := fetchInto(ctx, tmp, size, fetch); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	if err := os.Rename(tmp.Name(), filepath.Join(c.dir, fileID)); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	c.evict(fileID)
	return nil
}

func fetchInto(ctx context.Context, tmp *os.File, size int64, fetch func(ctx context.Context, w io.Writer) error) error {
	if err := fetch(ctx, tmp); err != nil {
		return err
	}
	if size < 0 {
		return nil
	}
	info, err := tmp.Stat()
	if err != nil {
		return err
	}
	if info.Size() != size {
		return fmt.Errorf("fetched %d bytes, want %d", info.Size(), size)
	}
	return nil
}

// 追加したばかりの keep は、それ単体で上限を超えていても消さない。
func (c *ContentCache) evict(keep string) {
	c.evictMu.Lock()
	defer c.evictMu.Unlock()

	entries, err := os.ReadDir(c.dir)
	if err != nil {
		return
	}
	type item struct {
		name  string
		size  int64
		mtime time.Time
	}
	var items []item
	var total int64
	for _, e := range entries {
		if e.IsDir() || strings.HasPrefix(e.Name(), tempPrefix) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		items = append(items, item{e.Name(), info.Size(), info.ModTime()})
		total += info.Size()
	}
	sort.Slice(items, func(i, j int) bool { return items[i].mtime.Before(items[j].mtime) })
	for _, it := range items {
		if total <= c.maxBytes {
			return
		}
		if it.name == keep {
			continue
		}
		if os.Remove(filepath.Join(c.dir, it.name)) == nil {
			total -= it.size
		}
	}
}
