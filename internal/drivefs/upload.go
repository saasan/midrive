package drivefs

import (
	"context"
	"log"
	"os"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"

	"midrive/internal/misskey"
)

// アップロード中のファイルにはまだ Misskey の ID がないので、inode 番号は ID のハッシュとは別の空間から配る。
// inodeNumber はこのビットを必ず落とす。
const uploadInoBit = 1 << 63

var lastUploadIno atomic.Uint64

// uploadNode は Create で作ったファイル。アップロードが終わると、一覧の項目は本物の DriveFile に
// 差し替わるが、カーネルはこの inode を忘れるまで使い続けるので、アップロード後の属性と中身も返す。
type uploadNode struct {
	fs.Inode
	fsys      *filesystem
	ino       uint64
	createdAt time.Time

	mu       sync.Mutex
	written  int64
	uploaded *misskey.DriveFile
}

var (
	_ fs.NodeGetattrer = (*uploadNode)(nil)
	_ fs.NodeOpener    = (*uploadNode)(nil)
	_ fs.NodeSetattrer = (*uploadNode)(nil)
	_ fs.NodeStatfser  = (*uploadNode)(nil)
)

func newUploadNode(fsys *filesystem) *uploadNode {
	return &uploadNode{fsys: fsys, ino: uploadInoBit | lastUploadIno.Add(1), createdAt: time.Now()}
}

func (n *uploadNode) Getattr(ctx context.Context, f fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	n.fillAttr(&out.Attr)
	return fs.OK
}

func (n *uploadNode) fillAttr(attr *fuse.Attr) {
	n.mu.Lock()
	defer n.mu.Unlock()
	attr.Mode = syscall.S_IFREG | 0o644
	attr.Ino = n.ino
	attr.Size = uint64(n.written)
	createdAt := n.createdAt
	if n.uploaded != nil {
		attr.Size = uint64(n.uploaded.Size)
		createdAt = n.uploaded.CreatedAt
	}
	attr.Blocks = (attr.Size + 511) / 512
	attr.SetTimes(nil, &createdAt, &createdAt)
	n.fsys.setOwner(attr)
}

func (n *uploadNode) grow(end int64) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.written = max(n.written, end)
}

func (n *uploadNode) finish(file misskey.DriveFile) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.uploaded = &file
}

func (n *uploadNode) uploadedID() (string, bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.uploaded == nil {
		return "", false
	}
	return n.uploaded.ID, true
}

// 書き込み中のファイルを別に開かせると、その書き込みは Misskey に届かない。
func (n *uploadNode) Open(ctx context.Context, flags uint32) (fs.FileHandle, uint32, syscall.Errno) {
	n.mu.Lock()
	uploaded := n.uploaded
	n.mu.Unlock()
	if uploaded == nil {
		return nil, 0, syscall.EBUSY
	}
	remote := &fileNode{fsys: n.fsys, id: uploaded.ID, size: uploaded.Size, createdAt: uploaded.CreatedAt, url: uploaded.URL}
	return remote.Open(ctx, flags)
}

func (n *uploadNode) Setattr(ctx context.Context, f fs.FileHandle, in *fuse.SetAttrIn, out *fuse.AttrOut) syscall.Errno {
	if _, ok := in.GetSize(); ok {
		return syscall.EPERM
	}
	n.fillAttr(&out.Attr)
	return fs.OK
}

func (n *uploadNode) Statfs(ctx context.Context, out *fuse.StatfsOut) syscall.Errno {
	return n.fsys.statfs(ctx, out)
}

// 既存の名前は上書きできない (Misskey には中身の置き換えがない) ので、O_EXCL がなくても EEXIST にする。
func (d *dirNode) Create(ctx context.Context, name string, flags uint32, mode uint32, out *fuse.EntryOut) (*fs.Inode, fs.FileHandle, uint32, syscall.Errno) {
	if isHidden(name) {
		return nil, nil, 0, syscall.EPERM
	}
	node := newUploadNode(d.fsys)
	if errno := d.reserveEntry(ctx, name, entry{upload: node}); errno != fs.OK {
		return nil, nil, 0, errno
	}
	tmp, err := os.CreateTemp(d.fsys.opts.TempDir, "upload-*")
	if err != nil {
		d.settleUpload(name, node, nil)
		return nil, nil, 0, fs.ToErrno(err)
	}
	inode := d.childInode(ctx, entry{upload: node}, &out.Attr)
	return inode, &uploadHandle{node: node, dir: d, name: name, tmp: tmp}, 0, fs.OK
}

type uploadHandle struct {
	node *uploadNode
	dir  *dirNode
	name string
	tmp  *os.File

	mu       sync.Mutex
	writeErr syscall.Errno
	finished bool
	result   syscall.Errno
}

var (
	_ fs.FileWriter   = (*uploadHandle)(nil)
	_ fs.FileFlusher  = (*uploadHandle)(nil)
	_ fs.FileReleaser = (*uploadHandle)(nil)
)

func (h *uploadHandle) Write(ctx context.Context, data []byte, off int64) (uint32, syscall.Errno) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.finished {
		return 0, syscall.EIO
	}
	end := off + int64(len(data))
	if limit := h.node.fsys.opts.MaxFileSize; limit > 0 && end > limit {
		h.writeErr = syscall.EFBIG
		return 0, h.writeErr
	}
	n, err := h.tmp.WriteAt(data, off)
	if err != nil {
		h.writeErr = fs.ToErrno(err)
		return uint32(n), h.writeErr
	}
	h.node.grow(end)
	return uint32(n), fs.OK
}

// Flush は dup した fd を閉じるたびに呼ばれるが、アップロードは最初の一回だけにする。
func (h *uploadHandle) Flush(ctx context.Context) syscall.Errno {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.finished {
		return h.result
	}
	h.finished = true
	h.result = h.writeErr
	if h.result == fs.OK {
		// カーネルは割り込まれた close の Flush の ctx を取り消す。途中で止めると、Misskey に
		// ファイルができたかどうか分からないまま項目を消すことになるので、最後まで送り切る。
		h.result = h.upload(context.WithoutCancel(ctx))
	}
	if h.result != fs.OK {
		h.dir.settleUpload(h.name, h.node, nil)
	}
	// RELEASE は close(2) が戻った後に非同期で届くので、一時ファイルはここで消す。
	h.discardTemp()
	return h.result
}

func (h *uploadHandle) upload(ctx context.Context) syscall.Errno {
	fsys := h.node.fsys
	if err := fsys.uploads.Acquire(ctx, 1); err != nil {
		return toErrno(err)
	}
	defer fsys.uploads.Release(1)
	file, err := fsys.opts.Client.UploadFile(ctx, h.tmp.Name(), h.name, h.dir.folderID)
	if err != nil {
		return toErrno(err)
	}
	h.node.finish(file)
	h.dir.settleUpload(h.name, h.node, &entry{file: &file})
	return fs.OK
}

// Flush を経ずに Release が来る (fd を持ったままプロセスが殺された) ときは何もアップロードしない。
func (h *uploadHandle) Release(ctx context.Context) syscall.Errno {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.finished {
		h.finished = true
		h.result = syscall.EIO
		h.dir.settleUpload(h.name, h.node, nil)
	}
	h.discardTemp()
	return fs.OK
}

func (h *uploadHandle) discardTemp() {
	if h.tmp == nil {
		return
	}
	h.tmp.Close()
	if err := os.Remove(h.tmp.Name()); err != nil {
		log.Printf("midrive: %v", err)
	}
	h.tmp = nil
}
