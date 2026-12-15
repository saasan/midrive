package drivefs

import (
	"context"
	"io"
	"os"
	"syscall"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"

	"midrive/internal/misskey"
)

type fileNode struct {
	fs.Inode
	fsys *filesystem
	file misskey.DriveFile
}

var (
	_ fs.NodeGetattrer = (*fileNode)(nil)
	_ fs.NodeOpener    = (*fileNode)(nil)
	_ fs.NodeStatfser  = (*fileNode)(nil)
)

func (n *fileNode) Getattr(ctx context.Context, f fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	n.fillAttr(&out.Attr)
	return fs.OK
}

func (n *fileNode) fillAttr(attr *fuse.Attr) {
	attr.Mode = syscall.S_IFREG | 0o644
	attr.Ino = inodeNumber(n.file.ID)
	attr.Size = uint64(n.file.Size)
	attr.Blocks = (attr.Size + 511) / 512
	attr.SetTimes(nil, &n.file.CreatedAt, &n.file.CreatedAt)
	n.fsys.setOwner(attr)
}

func (n *fileNode) Open(ctx context.Context, flags uint32) (fs.FileHandle, uint32, syscall.Errno) {
	if flags&syscall.O_ACCMODE != syscall.O_RDONLY || flags&syscall.O_TRUNC != 0 {
		return nil, 0, syscall.EPERM
	}
	f, err := n.fsys.opts.Cache.Open(ctx, n.file.ID, n.download)
	if err != nil {
		return nil, 0, toErrno(err)
	}
	return &readHandle{f: f}, 0, fs.OK
}

func (n *fileNode) download(ctx context.Context, w io.Writer) error {
	if err := n.fsys.downloads.Acquire(ctx, 1); err != nil {
		return err
	}
	defer n.fsys.downloads.Release(1)
	return n.fsys.opts.Client.Download(ctx, n.file.URL, w)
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
