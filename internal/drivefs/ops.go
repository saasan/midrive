package drivefs

import (
	"context"
	"strings"
	"syscall"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"
)

// 隠し名を拒むと、ファイルマネージャーは .Trash-<uid> を作れず完全削除に切り替える。
func isHidden(name string) bool {
	return strings.HasPrefix(name, ".")
}

func (d *dirNode) Mkdir(ctx context.Context, name string, mode uint32, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	if isHidden(name) {
		return nil, syscall.EPERM
	}
	_, exists, errno := d.lookupEntry(ctx, name)
	if errno != fs.OK {
		return nil, errno
	}
	if exists {
		return nil, syscall.EEXIST
	}
	folder, err := d.fsys.opts.Client.CreateFolder(ctx, name, d.folderID)
	if err != nil {
		return nil, toErrno(err)
	}
	e := entry{folder: &folder}
	d.putEntry(name, e)
	return d.childInode(ctx, e, &out.Attr), fs.OK
}

// targetEntry は name が今指す entry を返す。ただしカーネルが name を別の inode として
// 覚えていれば ENOENT にする。表示名のずらしは一覧の取り直しで付け替わるので、
// そのまま使うと利用者が選んだのとは別のファイルを消したり動かしたりしてしまう。
func (d *dirNode) targetEntry(ctx context.Context, name string) (entry, syscall.Errno) {
	e, ok, errno := d.lookupEntry(ctx, name)
	if errno != fs.OK {
		return entry{}, errno
	}
	if !ok {
		return entry{}, syscall.ENOENT
	}
	if known := d.GetChild(name); known != nil && !knownAs(known, e) {
		return entry{}, syscall.ENOENT
	}
	return e, fs.OK
}

// アップロードが終わると項目は本物のファイルに差し替わるが、カーネルはその名前を
// アップロード中の inode として覚えたままでいる。これも同じファイルとみなす。
func knownAs(known *fs.Inode, e entry) bool {
	if known.StableAttr().Ino == e.ino() {
		return true
	}
	u, ok := known.Operations().(*uploadNode)
	if !ok || e.file == nil {
		return false
	}
	id, uploaded := u.uploadedID()
	return uploaded && id == e.file.ID
}

func (d *dirNode) Rmdir(ctx context.Context, name string) syscall.Errno {
	e, errno := d.targetEntry(ctx, name)
	if errno != fs.OK {
		return errno
	}
	if e.folder == nil {
		return syscall.ENOTDIR
	}
	if err := d.fsys.opts.Client.DeleteFolder(ctx, e.folder.ID); err != nil {
		return toErrno(err)
	}
	d.dropEntry(name)
	return fs.OK
}

func (d *dirNode) Unlink(ctx context.Context, name string) syscall.Errno {
	e, errno := d.targetEntry(ctx, name)
	if errno != fs.OK {
		return errno
	}
	if e.upload != nil {
		return syscall.EBUSY
	}
	if e.file == nil {
		return syscall.EISDIR
	}
	if errno := d.fsys.protect.check(ctx, e.file.ID); errno != fs.OK {
		return errno
	}
	if err := d.fsys.opts.Client.DeleteFile(ctx, e.file.ID); err != nil {
		return toErrno(err)
	}
	d.dropEntry(name)
	return fs.OK
}

// Rename は d と dst のロックを同時には持たない。持てば、逆向きの移動と並ぶとデッドロックする。
func (d *dirNode) Rename(ctx context.Context, name string, newParent fs.InodeEmbedder, newName string, flags uint32) syscall.Errno {
	if flags&fs.RENAME_EXCHANGE != 0 {
		return syscall.EINVAL
	}
	// 隠し名でも、元から付いている名前のままの移動は新しく作るのではないので通す。
	if isHidden(newName) && newName != name {
		return syscall.EPERM
	}
	dst, ok := newParent.(*dirNode)
	if !ok {
		return syscall.EXDEV
	}
	src, errno := d.targetEntry(ctx, name)
	if errno != fs.OK {
		return errno
	}
	if src.upload != nil {
		return syscall.EBUSY
	}
	existing, exists, errno := dst.lookupEntry(ctx, newName)
	if errno != fs.OK {
		return errno
	}
	if exists {
		if existing.ino() == src.ino() {
			return fs.OK
		}
		return syscall.EEXIST
	}

	// 表示名は重複のずらしや ／ への置換を含むので、名前を変えない移動では名前を送らず Misskey 上の元の名前を保つ。
	var misskeyName *string
	if newName != name {
		misskeyName = &newName
	}
	moved, err := d.move(ctx, src, misskeyName, dst)
	if err != nil {
		return toErrno(err)
	}
	d.dropEntry(name)
	dst.putEntry(newName, moved)
	return fs.OK
}

func (d *dirNode) move(ctx context.Context, src entry, name *string, dst *dirNode) (entry, error) {
	client := d.fsys.opts.Client
	if src.folder != nil {
		folder, err := client.UpdateFolder(ctx, src.folder.ID, name, dst.folderID)
		return entry{folder: &folder}, err
	}
	file, err := client.UpdateFile(ctx, src.file.ID, name, dst.folderID)
	return entry{file: &file}, err
}

// mode・所有者・時刻の変更は Misskey に保存先がないので、エラーにせず受け流す。
// エラーにすると cp -p や rsync -a が失敗する。
func (d *dirNode) Setattr(ctx context.Context, f fs.FileHandle, in *fuse.SetAttrIn, out *fuse.AttrOut) syscall.Errno {
	d.fillAttr(&out.Attr)
	return fs.OK
}

func (n *fileNode) Setattr(ctx context.Context, f fs.FileHandle, in *fuse.SetAttrIn, out *fuse.AttrOut) syscall.Errno {
	if _, ok := in.GetSize(); ok {
		return syscall.EPERM
	}
	n.fillAttr(&out.Attr)
	return fs.OK
}
