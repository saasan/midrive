package drivefs

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/saasan/midrive/internal/misskey"
	"github.com/saasan/midrive/internal/misskey/fakemisskey"
)

func remoteFilesIn(t *testing.T, fake *fakemisskey.Server, folderID *string) []misskey.DriveFile {
	t.Helper()
	client := misskey.New(fake.URL(), fake.Token, misskey.WithRetry(5, time.Millisecond))
	files, err := client.ListFiles(t.Context(), folderID)
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func writeAndClose(path string, data []byte) (writeErr, closeErr error) {
	f, err := os.Create(path)
	if err != nil {
		return err, nil
	}
	_, writeErr = f.Write(data)
	return writeErr, f.Close()
}

func TestCopyFileUploads(t *testing.T) {
	mnt, fake := mountFake(t)
	pics := fake.AddFolder("pics", nil)
	data := []byte("jpeg bytes")

	if err := os.WriteFile(filepath.Join(mnt, "pics", "new.jpg"), data, 0o644); err != nil {
		t.Fatal(err)
	}

	files := remoteFilesIn(t, fake, &pics.ID)
	if len(files) != 1 || files[0].Name != "new.jpg" {
		t.Fatalf("files in pics = %v, want new.jpg", files)
	}
	if _, content, _ := fake.File(files[0].ID); !bytes.Equal(content, data) {
		t.Fatalf("content = %q, want %q", content, data)
	}
}

func TestUploadDuplicateContentCreatesNewFile(t *testing.T) {
	mnt, fake := mountFake(t)
	data := []byte("same content")
	existing := fake.AddFile("a.jpg", nil, data)
	pics := fake.AddFolder("pics", nil)

	if err := os.WriteFile(filepath.Join(mnt, "pics", "a.jpg"), data, 0o644); err != nil {
		t.Fatal(err)
	}

	files := remoteFilesIn(t, fake, &pics.ID)
	if len(files) != 1 || files[0].ID == existing.ID {
		t.Fatalf("files in pics = %v, want a new file other than %s", files, existing.ID)
	}
	if got := remoteFile(t, fake, existing.ID); got.FolderID != nil {
		t.Fatalf("existing file moved to %s", folderIDOf(got.FolderID))
	}
}

func TestCopyTreeShowsAllItemsImmediately(t *testing.T) {
	mnt, fake := mountFake(t, func(o *Options) { o.ListTTL = time.Hour })
	src := t.TempDir()
	for i := range 3 {
		dir := filepath.Join(src, "tree", fmt.Sprintf("dir%d", i))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for j := range 10 {
			if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%02d.jpg", j)), []byte{byte(i), byte(j)}, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	readDir(t, mnt)

	if err := os.CopyFS(mnt, os.DirFS(src)); err != nil {
		t.Fatal(err)
	}

	if got := readDir(t, filepath.Join(mnt, "tree")); len(got) != 3 {
		t.Fatalf("ReadDir(tree) = %v, want 3 folders", got)
	}
	for i := range 3 {
		got := readDir(t, filepath.Join(mnt, "tree", fmt.Sprintf("dir%d", i)))
		if len(got) != 10 {
			t.Fatalf("ReadDir(dir%d) = %v, want 10 files", i, got)
		}
	}
	if n := len(fake.Requests("drive/files/create")); n != 30 {
		t.Fatalf("drive/files/create requests = %d, want 30", n)
	}
}

func TestUploadRejectedByServerFailsClose(t *testing.T) {
	mnt, fake := mountFake(t)
	readDir(t, mnt)
	fake.FailNext("drive/files/create", 1, 400, "NO_FREE_SPACE")

	writeErr, closeErr := writeAndClose(filepath.Join(mnt, "new.jpg"), []byte("data"))

	if writeErr != nil {
		t.Fatal(writeErr)
	}
	wantErrno(t, "Close", closeErr, syscall.ENOSPC)
	if got := readDir(t, mnt); len(got) != 0 {
		t.Fatalf("ReadDir = %v, want empty", got)
	}
	_, err := os.Stat(filepath.Join(mnt, "new.jpg"))
	wantErrno(t, "Stat", err, syscall.ENOENT)
	if err := os.WriteFile(filepath.Join(mnt, "new.jpg"), []byte("data"), 0o644); err != nil {
		t.Fatalf("retry: %v", err)
	}
	if files := remoteFilesIn(t, fake, nil); len(files) != 1 {
		t.Fatalf("files = %v, want one", files)
	}
}

func TestUploadOverMaxFileSizeFails(t *testing.T) {
	mnt, fake := mountFake(t, func(o *Options) { o.MaxFileSize = 10 })

	writeErr, _ := writeAndClose(filepath.Join(mnt, "big.jpg"), make([]byte, 11))

	wantErrno(t, "Write", writeErr, syscall.EFBIG)
	if n := fake.Calls("drive/files/create"); n != 0 {
		t.Fatalf("drive/files/create calls = %d, want 0", n)
	}
	if got := readDir(t, mnt); len(got) != 0 {
		t.Fatalf("ReadDir = %v, want empty", got)
	}
}

func TestCreateExistingNameRejected(t *testing.T) {
	mnt, fake := mountFake(t)
	fake.AddFile("a.jpg", nil, []byte("a"))

	for _, flag := range []int{os.O_CREATE | os.O_EXCL | os.O_WRONLY, os.O_CREATE | os.O_WRONLY} {
		f, err := os.OpenFile(filepath.Join(mnt, "a.jpg"), flag, 0o644)
		if err == nil {
			f.Close()
		}
		// O_EXCL なしの既存ファイルは fileNode.Open に届いて EPERM になる。
		if flag&os.O_EXCL != 0 {
			wantErrno(t, "OpenFile", err, syscall.EEXIST)
		} else {
			wantErrno(t, "OpenFile", err, syscall.EPERM)
		}
	}
	if n := fake.Calls("drive/files/create"); n != 0 {
		t.Fatalf("drive/files/create calls = %d, want 0", n)
	}
}

func TestCreateDotFileRejected(t *testing.T) {
	mnt, fake := mountFake(t)

	_, err := os.Create(filepath.Join(mnt, ".directory"))

	wantErrno(t, "Create", err, syscall.EPERM)
	if n := fake.Calls("drive/files/create"); n != 0 {
		t.Fatalf("drive/files/create calls = %d, want 0", n)
	}
}

func TestUploadRetriesOnRateLimit(t *testing.T) {
	mnt, fake := mountFake(t)
	fake.FailNext("drive/files/create", 2, 429, "RATE_LIMIT_EXCEEDED")

	if err := os.WriteFile(filepath.Join(mnt, "new.jpg"), []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}

	if files := remoteFilesIn(t, fake, nil); len(files) != 1 {
		t.Fatalf("files = %v, want one", files)
	}
}

func TestUploadFailsCloseWithoutResendingAfterServerError(t *testing.T) {
	mnt, fake := mountFake(t)
	readDir(t, mnt)
	fake.FailNext("drive/files/create", 1, 502, "")

	writeErr, closeErr := writeAndClose(filepath.Join(mnt, "new.jpg"), []byte("data"))

	if writeErr != nil {
		t.Fatal(writeErr)
	}
	wantErrno(t, "Close", closeErr, syscall.EIO)
	if n := fake.Calls("drive/files/create"); n != 1 {
		t.Fatalf("drive/files/create calls = %d, want 1", n)
	}
}

func TestUploadLeavesNoTempFiles(t *testing.T) {
	tmp := filepath.Join(t.TempDir(), "not-yet-created")
	mnt, fake := mountFake(t, func(o *Options) { o.TempDir = tmp; o.MaxFileSize = 10 })

	if err := os.WriteFile(filepath.Join(mnt, "ok.jpg"), []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	fake.FailNext("drive/files/create", 1, 400, "NO_FREE_SPACE")
	writeAndClose(filepath.Join(mnt, "rejected.jpg"), []byte("rejected"))
	writeAndClose(filepath.Join(mnt, "big.jpg"), make([]byte, 11))

	// RELEASE は close(2) が戻った後に届くので、少し待つ。
	deadline := time.Now().Add(5 * time.Second)
	for {
		left, err := os.ReadDir(tmp)
		if err != nil {
			t.Fatal(err)
		}
		if len(left) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("TempDir has %v, want empty", left)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestFileBeingWrittenReportsWrittenSize(t *testing.T) {
	mnt, _ := mountFake(t)
	f, err := os.Create(filepath.Join(mnt, "new.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	if _, err := f.Write([]byte("12345")); err != nil {
		t.Fatal(err)
	}

	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != 5 {
		t.Fatalf("Size = %d, want 5", info.Size())
	}
	if got := readDir(t, mnt); !slices.Equal(got, []dirItem{{"new.jpg", false}}) {
		t.Fatalf("ReadDir = %v, want new.jpg", got)
	}
}

func TestUploadedFileCanBeReadStatedAndRemovedRightAway(t *testing.T) {
	mnt, fake := mountFake(t)
	path := filepath.Join(mnt, "new.jpg")
	data := []byte("uploaded")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != int64(len(data)) {
		t.Fatalf("Size = %d, want %d", info.Size(), len(data))
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, data) {
		t.Fatalf("ReadFile = %q, want %q", got, data)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if files := remoteFilesIn(t, fake, nil); len(files) != 0 {
		t.Fatalf("files = %v, want none", files)
	}
}

func TestRenameRightAfterUploadKeepsFile(t *testing.T) {
	mnt, fake := mountFake(t)
	if err := os.WriteFile(filepath.Join(mnt, "new.part"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := os.Rename(filepath.Join(mnt, "new.part"), filepath.Join(mnt, "new.jpg")); err != nil {
		t.Fatal(err)
	}

	files := remoteFilesIn(t, fake, nil)
	if len(files) != 1 || files[0].Name != "new.jpg" {
		t.Fatalf("files = %v, want new.jpg", files)
	}
}

func TestFileBeingWrittenCannotBeRemovedOrRenamed(t *testing.T) {
	mnt, fake := mountFake(t)
	path := filepath.Join(mnt, "new.jpg")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	wantErrno(t, "Remove", os.Remove(path), syscall.EBUSY)
	wantErrno(t, "Rename", os.Rename(path, filepath.Join(mnt, "other.jpg")), syscall.EBUSY)
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if files := waitForRemoteFiles(t, fake, nil, 1); len(files) != 1 || files[0].Name != "new.jpg" {
		t.Fatalf("files = %v, want new.jpg", files)
	}
}

// waitForRemoteFiles は RELEASE での送信を待つ。RELEASE は close(2) が戻った後に届く。
func waitForRemoteFiles(t *testing.T, fake *fakemisskey.Server, folderID *string, want int) []misskey.DriveFile {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		files := remoteFilesIn(t, fake, folderID)
		if len(files) >= want || time.Now().After(deadline) {
			return files
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func wantSingleRemoteFile(t *testing.T, fake *fakemisskey.Server, name string, content []byte) {
	t.Helper()
	files := waitForRemoteFiles(t, fake, nil, 1)
	if len(files) != 1 || files[0].Name != name {
		t.Fatalf("files = %v, want only %s", files, name)
	}
	if _, got, _ := fake.File(files[0].ID); !bytes.Equal(got, content) {
		t.Fatalf("content = %q, want %q", got, content)
	}
}

func TestWritesAfterClosingADuplicateFdAreUploaded(t *testing.T) {
	mnt, fake := mountFake(t)
	f, err := os.Create(filepath.Join(mnt, "out.txt"))
	if err != nil {
		t.Fatal(err)
	}
	dup, err := syscall.Dup(int(f.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Close(dup); err != nil {
		t.Fatal(err)
	}

	if _, err := f.Write([]byte("written later")); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	wantSingleRemoteFile(t, fake, "out.txt", []byte("written later"))
}

func TestShellRedirectionUploadsOutput(t *testing.T) {
	mnt, fake := mountFake(t)

	out, err := exec.Command("bash", "-c", "echo hello > "+filepath.Join(mnt, "r.txt")).CombinedOutput()
	if err != nil {
		t.Fatalf("bash: %v: %s", err, out)
	}

	wantSingleRemoteFile(t, fake, "r.txt", []byte("hello\n"))
}

func TestCreatingWithoutWritingUploadsEmptyFile(t *testing.T) {
	mnt, fake := mountFake(t)

	f, err := os.Create(filepath.Join(mnt, "empty.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	wantSingleRemoteFile(t, fake, "empty.txt", nil)
}

func TestWritesAfterAnUploadReplaceTheUploadedVersion(t *testing.T) {
	mnt, fake := mountFake(t)
	f, err := os.Create(filepath.Join(mnt, "log.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte("first ")); err != nil {
		t.Fatal(err)
	}
	dup, err := syscall.Dup(int(f.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Close(dup); err != nil {
		t.Fatal(err)
	}

	if _, err := f.Write([]byte("second")); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	wantSingleRemoteFile(t, fake, "log.txt", []byte("first second"))
	if n := len(fake.Requests("drive/files/create")); n != 2 {
		t.Fatalf("drive/files/create requests = %d, want 2", n)
	}
}

func TestMountRejectsOptionsThatCannotUpload(t *testing.T) {
	fake := fakemisskey.New(t)
	base := Options{
		Client:    misskey.New(fake.URL(), fake.Token),
		ListTTL:   time.Second,
		Uploads:   4,
		Downloads: 4,
		TempDir:   t.TempDir(),
	}
	for name, mut := range map[string]func(*Options){
		"empty TempDir": func(o *Options) { o.TempDir = "" },
		"no uploads":    func(o *Options) { o.Uploads = 0 },
		"no downloads":  func(o *Options) { o.Downloads = 0 },
	} {
		opts := base
		mut(&opts)
		if server, err := Mount(t.TempDir(), opts); err == nil {
			server.Unmount()
			t.Errorf("%s: Mount succeeded, want error", name)
		}
	}
}

func TestWritesAfterTheUploadedFileWasRenamedAreRejected(t *testing.T) {
	mnt, fake := mountFake(t)
	f, err := os.Create(filepath.Join(mnt, "draft.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte("v1")); err != nil {
		t.Fatal(err)
	}
	dup, err := syscall.Dup(int(f.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Close(dup); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(mnt, "draft.txt"), filepath.Join(mnt, "moved.txt")); err != nil {
		t.Fatal(err)
	}

	if _, err := f.Write([]byte("v2")); err != nil {
		t.Fatal(err)
	}
	wantErrno(t, "Close", f.Close(), syscall.EIO)

	time.Sleep(100 * time.Millisecond) // RELEASE が何も送らないことを確かめるため
	wantSingleRemoteFile(t, fake, "moved.txt", []byte("v1"))
}
