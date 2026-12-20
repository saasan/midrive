package drivefs

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/saasan/midrive/internal/misskey"
	"github.com/saasan/midrive/internal/misskey/fakemisskey"
)

type dirItem struct {
	name  string
	isDir bool
}

func readDir(t *testing.T, dir string) []dirItem {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var items []dirItem
	for _, e := range entries {
		items = append(items, dirItem{e.Name(), e.IsDir()})
	}
	return items
}

func TestRootListsFoldersAndFiles(t *testing.T) {
	mnt, fake := mountFake(t)
	fake.AddFolder("pics", nil)
	fake.AddFile("a.jpg", nil, []byte("a"))

	got := readDir(t, mnt)
	want := []dirItem{{"a.jpg", false}, {"pics", true}}
	if !slices.Equal(got, want) {
		t.Fatalf("ReadDir = %v, want %v", got, want)
	}
}

func TestNestedFolderIsBrowsable(t *testing.T) {
	mnt, fake := mountFake(t)
	pics := fake.AddFolder("pics", nil)
	year := fake.AddFolder("2024", &pics.ID)
	fake.AddFile("cat.jpg", &year.ID, []byte("meow"))

	got, err := os.ReadFile(filepath.Join(mnt, "pics", "2024", "cat.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "meow" {
		t.Fatalf("content = %q, want %q", got, "meow")
	}
}

func TestDuplicateNamesAreSuffixed(t *testing.T) {
	mnt, fake := mountFake(t)
	fake.AddFile("cat.jpg", nil, []byte("first"))
	fake.AddFile("cat.jpg", nil, []byte("second"))

	got := readDir(t, mnt)
	want := []dirItem{{"cat (2).jpg", false}, {"cat.jpg", false}}
	if !slices.Equal(got, want) {
		t.Fatalf("ReadDir = %v, want %v", got, want)
	}
	second, err := os.ReadFile(filepath.Join(mnt, "cat (2).jpg"))
	if err != nil {
		t.Fatal(err)
	}
	if string(second) != "second" {
		t.Fatalf("cat (2).jpg = %q, want %q", second, "second")
	}
}

func TestSlashInNameShownAsFullwidth(t *testing.T) {
	mnt, fake := mountFake(t)
	fake.AddFile("a/b.png", nil, []byte("png"))

	got, err := os.ReadFile(filepath.Join(mnt, "a／b.png"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "png" {
		t.Fatalf("content = %q, want %q", got, "png")
	}
}

func TestFileAttrsComeFromMisskey(t *testing.T) {
	mnt, fake := mountFake(t)
	f := fake.AddFile("a.jpg", nil, []byte("12345"))

	info, err := os.Stat(filepath.Join(mnt, "a.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != f.Size {
		t.Errorf("Size = %d, want %d", info.Size(), f.Size)
	}
	if !info.ModTime().Equal(f.CreatedAt) {
		t.Errorf("ModTime = %v, want %v", info.ModTime(), f.CreatedAt)
	}
	if info.Mode().Perm() != 0o644 {
		t.Errorf("Mode = %v, want 0644", info.Mode())
	}
}

func TestFileShrunkByCDNIsReadWholeAndStatsItsServedSize(t *testing.T) {
	mnt, fake := mountFake(t)
	f := fake.AddFile("a.png", nil, []byte("0123456789"))
	fake.ServeTransformed(f.ID, []byte("small"))
	path := filepath.Join(mnt, "a.png")

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "small" {
		t.Fatalf("content = %q, want %q", got, "small")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != 5 {
		t.Fatalf("Size after read = %d, want 5", info.Size())
	}
}

func TestFileGrownByCDNIsReadWhole(t *testing.T) {
	mnt, fake := mountFake(t)
	f := fake.AddFile("a.png", nil, []byte("0123"))
	fake.ServeTransformed(f.ID, []byte("0123456789abcdef"))
	path := filepath.Join(mnt, "a.png")
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "0123456789abcdef" {
		t.Fatalf("content = %q", got)
	}
}

func TestSecondReadUsesCache(t *testing.T) {
	mnt, fake := mountFake(t)
	f := fake.AddFile("a.jpg", nil, []byte("data"))
	path := filepath.Join(mnt, "a.jpg")

	for range 2 {
		if _, err := os.ReadFile(path); err != nil {
			t.Fatal(err)
		}
	}
	if n := fake.Calls("files/" + f.ID); n != 1 {
		t.Fatalf("content downloads = %d, want 1", n)
	}
}

func TestRemoteChangesAppearAfterTTL(t *testing.T) {
	mnt, fake := mountFake(t, func(o *Options) { o.ListTTL = 50 * time.Millisecond })
	fake.AddFile("a.jpg", nil, []byte("a"))
	readDir(t, mnt)

	fake.AddFile("b.jpg", nil, []byte("b"))
	time.Sleep(100 * time.Millisecond)

	got := readDir(t, mnt)
	want := []dirItem{{"a.jpg", false}, {"b.jpg", false}}
	if !slices.Equal(got, want) {
		t.Fatalf("ReadDir = %v, want %v", got, want)
	}
}

func TestStatfsReportsDriveCapacity(t *testing.T) {
	mnt, fake := mountFake(t)
	const capacity = 10 << 30
	fake.SetCapacity(capacity)

	var st syscall.Statfs_t
	if err := syscall.Statfs(mnt, &st); err != nil {
		t.Fatal(err)
	}
	if got := int64(st.Blocks) * st.Bsize; got != capacity {
		t.Fatalf("Blocks*Bsize = %d, want %d", got, capacity)
	}
}

func TestStatfsReusesDriveInfoForFiveSeconds(t *testing.T) {
	mnt, fake := mountFake(t)

	var st syscall.Statfs_t
	for range 2 {
		if err := syscall.Statfs(mnt, &st); err != nil {
			t.Fatal(err)
		}
	}

	if n := fake.Calls("drive"); n != 1 {
		t.Fatalf("drive calls = %d, want 1", n)
	}
	if statfsTTL != 5*time.Second {
		t.Fatalf("statfsTTL = %v, want 5s", statfsTTL)
	}
}

func TestToErrnoMapsMisskeyCodes(t *testing.T) {
	tests := []struct {
		err  error
		want syscall.Errno
	}{
		{&misskey.APIError{Status: 400, Code: "NO_SUCH_FILE"}, syscall.ENOENT},
		{&misskey.APIError{Status: 400, Code: "NO_SUCH_FOLDER"}, syscall.ENOENT},
		{&misskey.APIError{Status: 400, Code: "NO_SUCH_PARENT_FOLDER"}, syscall.ENOENT},
		{&misskey.APIError{Status: 400, Code: "HAS_CHILD_FILES_OR_FOLDERS"}, syscall.ENOTEMPTY},
		{&misskey.APIError{Status: 400, Code: "NO_FREE_SPACE"}, syscall.ENOSPC},
		{&misskey.APIError{Status: 400, Code: "MAX_FILE_SIZE_EXCEEDED"}, syscall.EFBIG},
		{&misskey.APIError{Status: 400, Code: "RECURSIVE_NESTING"}, syscall.EINVAL},
		{&misskey.APIError{Status: 400, Code: "INVALID_FILE_NAME"}, syscall.EINVAL},
		{&misskey.APIError{Status: 400, Code: "UNALLOWED_FILE_TYPE"}, syscall.EPERM},
		{&misskey.APIError{Status: 401, Code: "CREDENTIAL_REQUIRED"}, syscall.EACCES},
		{&misskey.APIError{Status: 403, Code: "PERMISSION_DENIED"}, syscall.EACCES},
		{&misskey.APIError{Status: 400, Code: "ACCESS_DENIED"}, syscall.EACCES},
		{&misskey.APIError{Status: 429, Code: "RATE_LIMIT_EXCEEDED"}, syscall.EAGAIN},
		{&misskey.APIError{Status: 500, Code: "INTERNAL_ERROR"}, syscall.EIO},
		{&misskey.APIError{Status: 400, Code: "SOMETHING_ELSE"}, syscall.EIO},
		{errors.New("connection refused"), syscall.EIO},
		{fmt.Errorf("download: %w", context.Canceled), syscall.EINTR},
	}
	for _, tt := range tests {
		if got := toErrno(tt.err); got != tt.want {
			t.Errorf("toErrno(%v) = %v, want %v", tt.err, got, tt.want)
		}
	}
}

func deleteRemoteFile(t *testing.T, fake *fakemisskey.Server, id string) {
	t.Helper()
	client := misskey.New(fake.URL(), fake.Token, misskey.WithRetry(5, time.Millisecond))
	if err := client.DeleteFile(t.Context(), id); err != nil {
		t.Fatal(err)
	}
}

func TestRemoteDeletionDisappearsAfterTTL(t *testing.T) {
	mnt, fake := mountFake(t, func(o *Options) { o.ListTTL = 50 * time.Millisecond })
	f := fake.AddFile("a.jpg", nil, []byte("a"))
	path := filepath.Join(mnt, "a.jpg")
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}

	deleteRemoteFile(t, fake, f.ID)
	time.Sleep(100 * time.Millisecond)

	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Stat after remote deletion: err = %v, want not exist", err)
	}
}

func TestShiftedDisplayNameFollowsFileID(t *testing.T) {
	mnt, fake := mountFake(t, func(o *Options) { o.ListTTL = 50 * time.Millisecond })
	first := fake.AddFile("cat.jpg", nil, []byte("first"))
	fake.AddFile("cat.jpg", nil, []byte("second"))
	before, err := os.Stat(filepath.Join(mnt, "cat (2).jpg"))
	if err != nil {
		t.Fatal(err)
	}

	deleteRemoteFile(t, fake, first.ID)
	time.Sleep(100 * time.Millisecond)

	got, err := os.ReadFile(filepath.Join(mnt, "cat.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "second" {
		t.Fatalf("cat.jpg = %q, want %q", got, "second")
	}
	after, err := os.Stat(filepath.Join(mnt, "cat.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) {
		t.Errorf("inode changed although the file ID is the same")
	}
	if _, err := os.Stat(filepath.Join(mnt, "cat (2).jpg")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Stat cat (2).jpg: err = %v, want not exist", err)
	}
}
