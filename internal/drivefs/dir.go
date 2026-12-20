package drivefs

import (
	"context"
	"maps"
	"sort"
	"sync"
	"syscall"
	"time"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"

	"github.com/saasan/midrive/internal/misskey"
	"github.com/saasan/midrive/internal/names"
)

// entry は folder・file・upload のどれか一つだけを持つ。upload は Misskey にまだないアップロード中のファイル。
type entry struct {
	folder *misskey.DriveFolder
	file   *misskey.DriveFile
	upload *uploadNode
}

// inode は表示名ではなく ID で決める。重複の削除などで表示名が別の ID を指すようになったとき、
// 古い inode を使い回してはならない。
func (e entry) ino() uint64 {
	if e.upload != nil {
		return e.upload.ino
	}
	return inodeNumber(e.id())
}

func (e entry) id() string {
	if e.folder != nil {
		return e.folder.ID
	}
	return e.file.ID
}

// name は表示名ではなく Misskey 上の元の名前。
func (e entry) name() string {
	if e.folder != nil {
		return e.folder.Name
	}
	return e.file.Name
}

func (e entry) createdAt() time.Time {
	if e.folder != nil {
		return e.folder.CreatedAt
	}
	return e.file.CreatedAt
}

func (e entry) mode() uint32 {
	if e.folder != nil {
		return syscall.S_IFDIR
	}
	return syscall.S_IFREG
}

// go-fuse は既知の inode 番号に既存の inode を使い回すので、ノードは初回 Lookup 時の値を持ち続ける。
// 自分の名前や親のように移動・名前変更で変わる値はノードに持たず、親 dirNode の entry から取る。
type dirNode struct {
	fs.Inode
	fsys *filesystem
	// ルートでは folderID が nil、createdAt がゼロ値。
	folderID  *string
	createdAt time.Time

	mu        sync.Mutex
	cached    map[string]entry
	fetchedAt time.Time
}

var (
	_ fs.NodeLookuper  = (*dirNode)(nil)
	_ fs.NodeReaddirer = (*dirNode)(nil)
	_ fs.NodeGetattrer = (*dirNode)(nil)
	_ fs.NodeStatfser  = (*dirNode)(nil)
	_ fs.NodeMkdirer   = (*dirNode)(nil)
	_ fs.NodeRmdirer   = (*dirNode)(nil)
	_ fs.NodeUnlinker  = (*dirNode)(nil)
	_ fs.NodeRenamer   = (*dirNode)(nil)
	_ fs.NodeSetattrer = (*dirNode)(nil)
	_ fs.NodeCreater   = (*dirNode)(nil)
)

func (d *dirNode) entries(ctx context.Context) (map[string]entry, syscall.Errno) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if errno := d.refreshLocked(ctx); errno != fs.OK {
		return nil, errno
	}
	return maps.Clone(d.cached), fs.OK
}

func (d *dirNode) lookupEntry(ctx context.Context, display string) (entry, bool, syscall.Errno) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if errno := d.refreshLocked(ctx); errno != fs.OK {
		return entry{}, false, errno
	}
	e, ok := d.cached[display]
	return e, ok, fs.OK
}

func (d *dirNode) refreshLocked(ctx context.Context) syscall.Errno {
	if d.cached != nil && time.Since(d.fetchedAt) < d.fsys.opts.ListTTL {
		return fs.OK
	}
	// 取り直した一覧はこのディレクトリを待つ全員で共有するので、一つの要求への FUSE の割り込みで失敗させない。
	fetched, err := d.fetch(context.WithoutCancel(ctx))
	if err != nil {
		return toErrno(err)
	}
	// アップロード中のファイルは Misskey の一覧にまだないが、書き込み中に見えなくなってはならない。
	for display, e := range d.cached {
		if _, taken := fetched[display]; e.upload != nil && !taken {
			fetched[display] = e
		}
	}
	d.cached = fetched
	d.fetchedAt = time.Now()
	return fs.OK
}

func (d *dirNode) fetch(ctx context.Context) (map[string]entry, error) {
	client := d.fsys.opts.Client
	folders, err := client.ListFolders(ctx, d.folderID)
	if err != nil {
		return nil, err
	}
	files, err := client.ListFiles(ctx, d.folderID)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]entry, len(folders)+len(files))
	for i := range folders {
		byID[folders[i].ID] = entry{folder: &folders[i]}
	}
	for i := range files {
		byID[files[i].ID] = entry{file: &files[i]}
	}
	items := make([]names.Item, 0, len(byID))
	for _, e := range byID {
		items = append(items, names.Item{ID: e.id(), Name: e.name(), CreatedAt: e.createdAt()})
	}
	result := make(map[string]entry, len(byID))
	for id, display := range names.Assign(items) {
		result[display] = byID[id]
	}
	return result, nil
}

func (d *dirNode) putEntry(display string, e entry) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.cached != nil {
		d.cached[display] = e
	}
}

// reserveEntry は display が空いているときだけ e を置く。確かめてから置くまでを一つのロックで行い、
// 同じ名前の同時作成を一つだけにする。
func (d *dirNode) reserveEntry(ctx context.Context, display string, e entry) syscall.Errno {
	d.mu.Lock()
	defer d.mu.Unlock()
	if errno := d.refreshLocked(ctx); errno != fs.OK {
		return errno
	}
	if _, exists := d.cached[display]; exists {
		return syscall.EEXIST
	}
	d.cached[display] = e
	return fs.OK
}

// settleUpload は display がまだこのアップロードを指しているときだけ、result に差し替えるか (nil なら) 消し、
// 差し替えたかどうかを返す。まだ一度も送っていなければ u か空き、送った版 previous があればその版を
// 指しているときに限る。一覧を取り直した後や、名前の変更・削除の後は別の項目を指していることがある。
func (d *dirNode) settleUpload(display string, u *uploadNode, previous *misskey.DriveFile, result *entry) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.holdsUploadLocked(display, u, previous) || d.cached == nil {
		return false
	}
	if result == nil {
		delete(d.cached, display)
	} else {
		d.cached[display] = *result
	}
	return true
}

func (d *dirNode) holdsUpload(display string, u *uploadNode, previous *misskey.DriveFile) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.holdsUploadLocked(display, u, previous)
}

func (d *dirNode) holdsUploadLocked(display string, u *uploadNode, previous *misskey.DriveFile) bool {
	current, exists := d.cached[display]
	if previous == nil {
		return !exists || current.upload == u
	}
	return current.file != nil && current.file.ID == previous.ID
}

// relookup はカーネルに display を引き直させる。そうしないとカーネルは EntryTimeout の間、
// 消えた項目やアップロード中の inode を display として使い続ける。
func (d *dirNode) relookup(display string, u *uploadNode) {
	if d.GetChild(display) == u.EmbeddedInode() {
		d.RmChild(display)
	}
	d.NotifyEntry(display)
}

func (d *dirNode) dropEntry(display string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.cached, display)
}

func (d *dirNode) Lookup(ctx context.Context, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	e, ok, errno := d.lookupEntry(ctx, name)
	if errno != fs.OK {
		return nil, errno
	}
	if !ok {
		return nil, syscall.ENOENT
	}
	return d.childInode(ctx, e, &out.Attr), fs.OK
}

func (d *dirNode) childInode(ctx context.Context, e entry, attr *fuse.Attr) *fs.Inode {
	stable := fs.StableAttr{Mode: e.mode(), Ino: e.ino()}
	var node fs.InodeEmbedder
	switch {
	case e.upload != nil:
		e.upload.fillAttr(attr)
		node = e.upload
	case e.folder != nil:
		child := &dirNode{fsys: d.fsys, folderID: &e.folder.ID, createdAt: e.folder.CreatedAt}
		child.fillAttr(attr)
		node = child
	default:
		node = &fileNode{fsys: d.fsys, id: e.file.ID, size: e.file.Size, createdAt: e.file.CreatedAt, url: e.file.URL}
	}
	inode := d.NewInode(ctx, node, stable)
	// 既知の inode 番号なら NewInode は既存のノードを返す。取得済みの実際の大きさを見せるため、
	// 新しく作った node ではなく返ってきたノードから属性を取る。
	if file, ok := inode.Operations().(*fileNode); ok {
		file.fillAttr(attr)
	}
	return inode
}

func (d *dirNode) Readdir(ctx context.Context) (fs.DirStream, syscall.Errno) {
	all, errno := d.entries(ctx)
	if errno != fs.OK {
		return nil, errno
	}
	list := make([]fuse.DirEntry, 0, len(all))
	for display, e := range all {
		list = append(list, fuse.DirEntry{Name: display, Mode: e.mode(), Ino: e.ino()})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	return fs.NewListDirStream(list), fs.OK
}

func (d *dirNode) Getattr(ctx context.Context, f fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	d.fillAttr(&out.Attr)
	return fs.OK
}

func (d *dirNode) fillAttr(attr *fuse.Attr) {
	attr.Mode = syscall.S_IFDIR | 0o755
	if d.folderID != nil {
		attr.Ino = inodeNumber(*d.folderID)
	}
	if !d.createdAt.IsZero() {
		attr.SetTimes(nil, &d.createdAt, &d.createdAt)
	}
	d.fsys.setOwner(attr)
}

func (d *dirNode) Statfs(ctx context.Context, out *fuse.StatfsOut) syscall.Errno {
	return d.fsys.statfs(ctx, out)
}
