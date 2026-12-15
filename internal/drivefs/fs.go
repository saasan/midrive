// Package drivefs は Misskey のドライブを FUSE ファイルシステムとして見せる。
package drivefs

import (
	"context"
	"errors"
	"hash/fnv"
	"os"
	"syscall"
	"time"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"
	"golang.org/x/sync/semaphore"

	"midrive/internal/cache"
	"midrive/internal/misskey"
)

const blockSize = 4096

type Options struct {
	Client      *misskey.Client
	Cache       *cache.ContentCache
	ListTTL     time.Duration
	Uploads     int
	Downloads   int
	MaxFileSize int64
	TempDir     string
	UID, GID    uint32
}

type filesystem struct {
	opts      Options
	uploads   *semaphore.Weighted
	downloads *semaphore.Weighted
	protect   *protector
}

func Mount(dir string, opts Options) (*fuse.Server, error) {
	if opts.TempDir == "" {
		return nil, errors.New("drivefs: Options.TempDir is empty")
	}
	if opts.Uploads <= 0 || opts.Downloads <= 0 {
		return nil, errors.New("drivefs: Options.Uploads and Options.Downloads must be positive")
	}
	if err := os.MkdirAll(opts.TempDir, 0o700); err != nil {
		return nil, err
	}
	fsys := &filesystem{
		opts:      opts,
		uploads:   semaphore.NewWeighted(int64(opts.Uploads)),
		downloads: semaphore.NewWeighted(int64(opts.Downloads)),
		protect:   newProtector(opts.Client),
	}
	// カーネルの dentry / 属性キャッシュを ListTTL より長くすると、
	// dirNode の一覧を取り直してもカーネルが古い名前と inode を使い続ける。
	timeout := opts.ListTTL
	return fs.Mount(dir, &dirNode{fsys: fsys}, &fs.Options{
		EntryTimeout:    &timeout,
		AttrTimeout:     &timeout,
		NegativeTimeout: &timeout,
		UID:             opts.UID,
		GID:             opts.GID,
		MountOptions: fuse.MountOptions{
			FsName: "midrive:" + opts.Client.Host(),
			Name:   "midrive",
		},
	})
}

func inodeNumber(id string) uint64 {
	h := fnv.New64()
	h.Write([]byte(id))
	return h.Sum64() &^ uploadInoBit
}

func (fsys *filesystem) setOwner(attr *fuse.Attr) {
	attr.Uid = fsys.opts.UID
	attr.Gid = fsys.opts.GID
}

func (fsys *filesystem) statfs(ctx context.Context, out *fuse.StatfsOut) syscall.Errno {
	info, err := fsys.opts.Client.Drive(ctx)
	if err != nil {
		return toErrno(err)
	}
	free := max(info.Capacity-info.Usage, 0)
	out.Bsize = blockSize
	out.Frsize = blockSize
	out.Blocks = uint64(info.Capacity) / blockSize
	out.Bfree = uint64(free) / blockSize
	out.Bavail = out.Bfree
	out.NameLen = 255
	return fs.OK
}
