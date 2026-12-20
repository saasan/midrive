package drivefs

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/saasan/midrive/internal/misskey"
	"github.com/saasan/midrive/internal/misskey/fakemisskey"
)

func remoteFile(t *testing.T, fake *fakemisskey.Server, id string) misskey.DriveFile {
	t.Helper()
	f, _, ok := fake.File(id)
	if !ok {
		t.Fatalf("file %s is gone from Misskey", id)
	}
	return f
}

func remoteFolder(t *testing.T, fake *fakemisskey.Server, id string) misskey.DriveFolder {
	t.Helper()
	f, ok := fake.Folder(id)
	if !ok {
		t.Fatalf("folder %s is gone from Misskey", id)
	}
	return f
}

func wantErrno(t *testing.T, op string, err error, want syscall.Errno) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("%s: err = %v, want %v", op, err, want)
	}
}

func folderIDOf(id *string) string {
	if id == nil {
		return "<root>"
	}
	return *id
}

func TestMkdirCreatesFolder(t *testing.T) {
	mnt, fake := mountFake(t)
	pics := fake.AddFolder("pics", nil)
	readDir(t, filepath.Join(mnt, "pics"))

	if err := os.Mkdir(filepath.Join(mnt, "pics", "new"), 0o755); err != nil {
		t.Fatal(err)
	}

	got := readDir(t, filepath.Join(mnt, "pics"))
	if want := []dirItem{{"new", true}}; !slices.Equal(got, want) {
		t.Fatalf("ReadDir = %v, want %v", got, want)
	}
	reqs := fake.Requests("drive/folders/create")
	if len(reqs) != 1 || reqs[0]["name"] != "new" || reqs[0]["parentId"] != pics.ID {
		t.Fatalf("drive/folders/create requests = %v, want one for new under %s", reqs, pics.ID)
	}
}

func TestMkdirDotNameRejected(t *testing.T) {
	mnt, fake := mountFake(t)

	err := os.Mkdir(filepath.Join(mnt, ".Trash-1000"), 0o755)

	wantErrno(t, "Mkdir", err, syscall.EPERM)
	if n := fake.Calls("drive/folders/create"); n != 0 {
		t.Fatalf("drive/folders/create calls = %d, want 0", n)
	}
}

func TestMkdirExistingNameRejected(t *testing.T) {
	mnt, fake := mountFake(t)
	fake.AddFile("pics", nil, []byte("not a folder"))

	err := os.Mkdir(filepath.Join(mnt, "pics"), 0o755)

	wantErrno(t, "Mkdir", err, syscall.EEXIST)
	if n := fake.Calls("drive/folders/create"); n != 0 {
		t.Fatalf("drive/folders/create calls = %d, want 0", n)
	}
}

func TestRenameFileWithinFolder(t *testing.T) {
	mnt, fake := mountFake(t)
	f := fake.AddFile("a.jpg", nil, []byte("a"))

	if err := os.Rename(filepath.Join(mnt, "a.jpg"), filepath.Join(mnt, "b.jpg")); err != nil {
		t.Fatal(err)
	}

	if got := remoteFile(t, fake, f.ID); got.Name != "b.jpg" {
		t.Fatalf("Name = %q, want %q", got.Name, "b.jpg")
	}
	if got, want := readDir(t, mnt), []dirItem{{"b.jpg", false}}; !slices.Equal(got, want) {
		t.Fatalf("ReadDir = %v, want %v", got, want)
	}
}

func TestMoveFileToOtherFolderKeepsID(t *testing.T) {
	mnt, fake := mountFake(t)
	pics := fake.AddFolder("pics", nil)
	f := fake.AddFile("a.jpg", nil, []byte("a"))

	if err := os.Rename(filepath.Join(mnt, "a.jpg"), filepath.Join(mnt, "pics", "a.jpg")); err != nil {
		t.Fatal(err)
	}

	got := remoteFile(t, fake, f.ID)
	if folderIDOf(got.FolderID) != pics.ID || got.Name != "a.jpg" {
		t.Fatalf("file = {Name: %q, FolderID: %s}, want {a.jpg, %s}", got.Name, folderIDOf(got.FolderID), pics.ID)
	}
	content, err := os.ReadFile(filepath.Join(mnt, "pics", "a.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "a" {
		t.Fatalf("content = %q, want %q", content, "a")
	}
}

func TestMoveFileToRoot(t *testing.T) {
	mnt, fake := mountFake(t)
	pics := fake.AddFolder("pics", nil)
	f := fake.AddFile("a.jpg", &pics.ID, []byte("a"))

	if err := os.Rename(filepath.Join(mnt, "pics", "a.jpg"), filepath.Join(mnt, "a.jpg")); err != nil {
		t.Fatal(err)
	}

	if got := remoteFile(t, fake, f.ID); got.FolderID != nil {
		t.Fatalf("FolderID = %s, want <root>", folderIDOf(got.FolderID))
	}
}

func TestMoveFolderIntoFolder(t *testing.T) {
	mnt, fake := mountFake(t)
	pics := fake.AddFolder("pics", nil)
	x := fake.AddFolder("x", nil)

	if err := os.Rename(filepath.Join(mnt, "x"), filepath.Join(mnt, "pics", "x")); err != nil {
		t.Fatal(err)
	}

	if got := remoteFolder(t, fake, x.ID); folderIDOf(got.ParentID) != pics.ID {
		t.Fatalf("ParentID = %s, want %s", folderIDOf(got.ParentID), pics.ID)
	}
	if got, want := readDir(t, filepath.Join(mnt, "pics")), []dirItem{{"x", true}}; !slices.Equal(got, want) {
		t.Fatalf("ReadDir pics = %v, want %v", got, want)
	}
}

func TestMoveKeepsOriginalNameOfSuffixedFile(t *testing.T) {
	mnt, fake := mountFake(t)
	other := fake.AddFolder("other", nil)
	fake.AddFile("cat.jpg", nil, []byte("first"))
	second := fake.AddFile("cat.jpg", nil, []byte("second"))

	if err := os.Rename(filepath.Join(mnt, "cat (2).jpg"), filepath.Join(mnt, "other", "cat (2).jpg")); err != nil {
		t.Fatal(err)
	}

	got := remoteFile(t, fake, second.ID)
	if got.Name != "cat.jpg" || folderIDOf(got.FolderID) != other.ID {
		t.Fatalf("file = {Name: %q, FolderID: %s}, want {cat.jpg, %s}", got.Name, folderIDOf(got.FolderID), other.ID)
	}
}

func TestMoveKeepsOriginalNameWithSlash(t *testing.T) {
	mnt, fake := mountFake(t)
	fake.AddFolder("other", nil)
	f := fake.AddFile("a/b.png", nil, []byte("png"))

	if err := os.Rename(filepath.Join(mnt, "a／b.png"), filepath.Join(mnt, "other", "a／b.png")); err != nil {
		t.Fatal(err)
	}

	if got := remoteFile(t, fake, f.ID); got.Name != "a/b.png" {
		t.Fatalf("Name = %q, want %q", got.Name, "a/b.png")
	}
}

func TestRenameOntoExistingRejected(t *testing.T) {
	mnt, fake := mountFake(t)
	a := fake.AddFile("a.jpg", nil, []byte("a"))
	b := fake.AddFile("b.jpg", nil, []byte("b"))

	err := os.Rename(filepath.Join(mnt, "a.jpg"), filepath.Join(mnt, "b.jpg"))

	wantErrno(t, "Rename", err, syscall.EEXIST)
	if got := remoteFile(t, fake, a.ID); got.Name != "a.jpg" {
		t.Errorf("a.jpg renamed to %q", got.Name)
	}
	remoteFile(t, fake, b.ID)
}

func TestRenameOntoSamePathSucceeds(t *testing.T) {
	mnt, fake := mountFake(t)
	fake.AddFile("a.jpg", nil, []byte("a"))
	path := filepath.Join(mnt, "a.jpg")

	if err := os.Rename(path, path); err != nil {
		t.Fatal(err)
	}

	if n := fake.Calls("drive/files/update"); n != 0 {
		t.Fatalf("drive/files/update calls = %d, want 0", n)
	}
}

func TestRenameToDotNameRejected(t *testing.T) {
	mnt, fake := mountFake(t)
	f := fake.AddFile("a.jpg", nil, []byte("a"))

	err := os.Rename(filepath.Join(mnt, "a.jpg"), filepath.Join(mnt, ".a.jpg"))

	wantErrno(t, "Rename", err, syscall.EPERM)
	if got := remoteFile(t, fake, f.ID); got.Name != "a.jpg" {
		t.Fatalf("Name = %q, want %q", got.Name, "a.jpg")
	}
}

func TestMoveKeepsExistingDotName(t *testing.T) {
	mnt, fake := mountFake(t)
	other := fake.AddFolder("other", nil)
	f := fake.AddFile(".hidden", nil, []byte("x"))

	if err := os.Rename(filepath.Join(mnt, ".hidden"), filepath.Join(mnt, "other", ".hidden")); err != nil {
		t.Fatal(err)
	}

	got := remoteFile(t, fake, f.ID)
	if got.Name != ".hidden" || folderIDOf(got.FolderID) != other.ID {
		t.Fatalf("file = {Name: %q, FolderID: %s}, want {.hidden, %s}", got.Name, folderIDOf(got.FolderID), other.ID)
	}
}

func TestMoveWithoutRenamingLeavesMisskeyNameUntouched(t *testing.T) {
	mnt, fake := mountFake(t)
	fake.AddFolder("other", nil)
	fake.AddFile("a..b.jpg", nil, []byte("x"))

	if err := os.Rename(filepath.Join(mnt, "a..b.jpg"), filepath.Join(mnt, "other", "a..b.jpg")); err != nil {
		t.Fatal(err)
	}

	if v, ok := fake.Requests("drive/files/update")[0]["name"]; ok {
		t.Fatalf("sent name %v, want it omitted so the server does not re-validate it", v)
	}
}

func TestTruncateExistingFileRejected(t *testing.T) {
	mnt, fake := mountFake(t)
	f := fake.AddFile("a.jpg", nil, []byte("12345"))

	err := os.Truncate(filepath.Join(mnt, "a.jpg"), 0)

	wantErrno(t, "Truncate", err, syscall.EPERM)
	if got := remoteFile(t, fake, f.ID); got.Size != 5 {
		t.Fatalf("Size = %d, want 5", got.Size)
	}
}

func TestOpenExistingFileForWritingRejected(t *testing.T) {
	mnt, fake := mountFake(t)
	existing := fake.AddFile("a.jpg", nil, []byte("a"))
	path := filepath.Join(mnt, "a.jpg")

	for _, flag := range []int{os.O_WRONLY, os.O_RDWR, os.O_RDONLY | os.O_TRUNC} {
		f, err := os.OpenFile(path, flag, 0)
		if err == nil {
			f.Close()
		}
		wantErrno(t, "OpenFile", err, syscall.EPERM)
	}
	if _, content, _ := fake.File(existing.ID); string(content) != "a" {
		t.Fatalf("content = %q, want %q", content, "a")
	}
}

func TestChmodAndUtimesAreAccepted(t *testing.T) {
	mnt, fake := mountFake(t)
	fake.AddFolder("pics", nil)
	fake.AddFile("a.jpg", nil, []byte("a"))
	before := fake.Calls("drive/files/update") + fake.Calls("drive/folders/update")

	for _, name := range []string{"a.jpg", "pics"} {
		path := filepath.Join(mnt, name)
		if err := os.Chmod(path, 0o600); err != nil {
			t.Fatalf("Chmod %s: %v", name, err)
		}
		stamp := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
		if err := os.Chtimes(path, stamp, stamp); err != nil {
			t.Fatalf("Chtimes %s: %v", name, err)
		}
	}

	if after := fake.Calls("drive/files/update") + fake.Calls("drive/folders/update"); after != before {
		t.Fatalf("update calls = %d, want %d", after, before)
	}
}

func TestRmdirDeletesEmptyFolder(t *testing.T) {
	mnt, fake := mountFake(t)
	pics := fake.AddFolder("pics", nil)

	if err := os.Remove(filepath.Join(mnt, "pics")); err != nil {
		t.Fatal(err)
	}

	if _, ok := fake.Folder(pics.ID); ok {
		t.Fatal("folder still exists on Misskey")
	}
	if got := readDir(t, mnt); len(got) != 0 {
		t.Fatalf("ReadDir = %v, want empty", got)
	}
}

func TestRmdirNonEmptyReturnsENOTEMPTY(t *testing.T) {
	mnt, fake := mountFake(t)
	pics := fake.AddFolder("pics", nil)
	fake.AddFile("a.jpg", &pics.ID, []byte("a"))

	err := syscall.Rmdir(filepath.Join(mnt, "pics"))

	wantErrno(t, "Rmdir", err, syscall.ENOTEMPTY)
	remoteFolder(t, fake, pics.ID)
}

func TestRenameOfShiftedNameDoesNotMoveAnotherFile(t *testing.T) {
	mnt, fake, _, second := mountWithShiftedNames(t)

	err := os.Rename(filepath.Join(mnt, "cat.jpg"), filepath.Join(mnt, "moved.jpg"))

	wantErrno(t, "Rename", err, syscall.ENOENT)
	if got := remoteFile(t, fake, second.ID); got.Name != "cat.jpg" {
		t.Fatalf("other file renamed to %q", got.Name)
	}
}
