package drivefs

import (
	"context"
	"io"
	"os"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"
)

// go-fuse は既知の inode 番号に既存の inode を使い回すので、ノードは初回 Lookup 時の値を持ち続ける。
// 名前や所属フォルダは移動・名前変更で古くなるため持たず、親 dirNode の entry から取る。
// ここには同じ Misskey ID の間は変わらない値だけを置く。
type fileNode struct {
	fs.Inode
	fsys      *filesystem
	id        string
	size      int64
	createdAt time.Time
	url       string
	// CDN が最適化した中身は API の記録 (size) と大きさが違う。取得後は実際の大きさを見せる。
	servedSize atomic.Pointer[int64]
}

var (
	_ fs.NodeGetattrer = (*fileNode)(nil)
	_ fs.NodeOpener    = (*fileNode)(nil)
	_ fs.NodeStatfser  = (*fileNode)(nil)
	_ fs.NodeSetattrer = (*fileNode)(nil)
)

func (n *fileNode) Getattr(ctx context.Context, f fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	n.fillAttr(&out.Attr)
	return fs.OK
}

func (n *fileNode) fillAttr(attr *fuse.Attr) {
	attr.Mode = syscall.S_IFREG | 0o644
	attr.Ino = inodeNumber(n.id)
	attr.Size = uint64(n.contentSize())
	attr.Blocks = (attr.Size + 511) / 512
	attr.SetTimes(nil, &n.createdAt, &n.createdAt)
	n.fsys.setOwner(attr)
}

func (n *fileNode) contentSize() int64 {
	if served := n.servedSize.Load(); served != nil {
		return *served
	}
	return n.size
}

func (n *fileNode) Open(ctx context.Context, flags uint32) (fs.FileHandle, uint32, syscall.Errno) {
	if flags&syscall.O_ACCMODE != syscall.O_RDONLY || flags&syscall.O_TRUNC != 0 {
		return nil, 0, syscall.EPERM
	}
	f, err := n.fsys.opts.Cache.Open(ctx, n.id, n.download)
	if err != nil {
		return nil, 0, toErrno(err)
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, 0, toErrno(err)
	}
	if served := info.Size(); served != n.contentSize() {
		n.servedSize.Store(&served)
		// カーネルが持つ古い大きさのままだと、大きくなった中身を途中までしか読まない。
		// offset が負なら属性だけを無効にし、ページキャッシュには触れない。
		_ = n.NotifyContent(-1, 0)
	}
	return &readHandle{f: f}, 0, fs.OK
}

func (n *fileNode) download(ctx context.Context, w io.Writer) error {
	if err := n.fsys.downloads.Acquire(ctx, 1); err != nil {
		return err
	}
	defer n.fsys.downloads.Release(1)
	return n.fsys.opts.Client.Download(ctx, n.url, w)
}

func (n *fileNode) Statfs(ctx context.Context, out *fuse.StatfsOut) syscall.Errno {
	return n.fsys.statfs(ctx, out)
}

type readHandle struct {
	f *os.File
}

var (
	_ fs.FileReader   = (*readHandle)(nil)
	_ fs.FileReleaser = (*readHandle)(nil)
)

func (h *readHandle) Read(ctx context.Context, dest []byte, off int64) (fuse.ReadResult, syscall.Errno) {
	n, err := h.f.ReadAt(dest, off)
	if err != nil && err != io.EOF {
		return nil, fs.ToErrno(err)
	}
	return fuse.ReadResultData(dest[:n]), fs.OK
}

func (h *readHandle) Release(ctx context.Context) syscall.Errno {
	return fs.ToErrno(h.f.Close())
}
