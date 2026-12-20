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

	"github.com/saasan/midrive/internal/misskey"
)

// アップロード中のファイルにはまだ Misskey の ID がないので、inode 番号は ID のハッシュとは別の空間から配る。
// inodeNumber はこのビットを必ず落とす。
const uploadInoBit = 1 << 63

var lastUploadIno atomic.Uint64

// uploadNode は Create で作ったファイル。アップロードが終わると、一覧の項目は本物の DriveFile に
// 差し替わるが、開いたままの fd はこの inode を使い続けるので、アップロード後の属性と中身も返す。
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
		d.settleUpload(name, node, nil, nil)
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
	// dirty は最後に送ってから書き込みがあったこと。作ったばかりの空のファイルは dirty ではない。
	dirty    bool
	uploaded *misskey.DriveFile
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
	if h.writeErr != fs.OK {
		return 0, h.writeErr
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
	h.dirty = true
	h.node.grow(end)
	return uint32(n), fs.OK
}

// Flush は close のたびに来る。シェルのリダイレクトは open → dup2 → close の後に書くので、
// 最初の Flush で送ってしまうと空のファイルができ、その後の書き込みが届かない。
// そのため送るのは書き込みが溜まっているときだけにする。
func (h *uploadHandle) Flush(ctx context.Context) syscall.Errno {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.writeErr != fs.OK {
		h.result = h.writeErr
		h.abandon()
		return h.result
	}
	if !h.dirty {
		return h.result
	}
	// カーネルは割り込まれた close の Flush の ctx を取り消す。途中で止めると、Misskey に
	// ファイルができたかどうか分からないまま項目を消すことになるので、最後まで送り切る。
	h.result = h.upload(context.WithoutCancel(ctx))
	return h.result
}

// Release は close(2) が戻った後に非同期で届くので、ここでの失敗は呼び出し元に返せずログに残すだけになる。
// FLUSH はプロセスが殺されたときも含めて close のたびに届くので、ここで送るのは、書き込みのないまま
// 閉じたファイル (touch など) と、最後の Flush の後に書かれた分だけ。
func (h *uploadHandle) Release(ctx context.Context) syscall.Errno {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.writeErr != fs.OK {
		h.abandon()
	} else if h.result == fs.OK && (h.uploaded == nil || h.dirty) {
		if errno := h.upload(context.WithoutCancel(ctx)); errno != fs.OK {
			log.Printf("midrive: upload of %s failed after close: %v", h.name, errno)
		}
	}
	h.tmp.Close()
	if err := os.Remove(h.tmp.Name()); err != nil {
		log.Printf("midrive: %v", err)
	}
	return fs.OK
}

func (h *uploadHandle) upload(ctx context.Context) syscall.Errno {
	fsys := h.node.fsys
	previous := h.uploaded
	// 送った版が名前の変更・削除・置き換えで h.name から離れたら、残りの書き込みはどこにも置けない。
	// 元の名前に作り直すと、消したはずのファイルが戻ったり、移した先と二重になったりする。
	if previous != nil && !h.dir.holdsUpload(h.name, h.node, previous) {
		log.Printf("midrive: discarding writes to %s: it was renamed, deleted or replaced after upload", h.name)
		h.dirty = false
		return syscall.EIO
	}
	if err := fsys.uploads.Acquire(ctx, 1); err != nil {
		h.abandon()
		return toErrno(err)
	}
	file, err := fsys.opts.Client.UploadFile(ctx, h.tmp.Name(), h.name, h.dir.folderID)
	fsys.uploads.Release(1)
	if err != nil {
		log.Printf("midrive: upload of %s failed: %v", h.name, err)
		h.abandon()
		return toErrno(err)
	}
	h.uploaded = &file
	h.dirty = false
	h.node.finish(file)
	settled := h.dir.settleUpload(h.name, h.node, previous, &entry{file: &file})
	h.dir.relookup(h.name, h.node)
	if previous != nil && settled {
		h.discardPrevious(ctx, previous.ID)
	}
	return fs.OK
}

// abandon はまだ一度も送れていないファイルの項目を消す。送れた版があれば、それが残っているので項目も残す。
func (h *uploadHandle) abandon() {
	if h.uploaded != nil {
		return
	}
	h.dir.settleUpload(h.name, h.node, nil, nil)
	h.dir.relookup(h.name, h.node)
}

// 前の版は新しい版に置き換わったので消すが、その間にノートなどに添付されていれば残す。
func (h *uploadHandle) discardPrevious(ctx context.Context, id string) {
	if errno := h.node.fsys.protect.check(ctx, id); errno != fs.OK {
		log.Printf("midrive: keeping previous version %s of %s: %v", id, h.name, errno)
		return
	}
	if err := h.node.fsys.opts.Client.DeleteFile(ctx, id); err != nil {
		log.Printf("midrive: deleting previous version %s of %s: %v", id, h.name, err)
	}
}
