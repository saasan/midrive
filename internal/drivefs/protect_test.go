package drivefs

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/saasan/midrive/internal/misskey"
	"github.com/saasan/midrive/internal/misskey/fakemisskey"
)

func TestUnlinkDeletesUnattachedFile(t *testing.T) {
	mnt, fake := mountFake(t)
	f := fake.AddFile("a.jpg", nil, []byte("a"))

	if err := os.Remove(filepath.Join(mnt, "a.jpg")); err != nil {
		t.Fatal(err)
	}

	if _, _, ok := fake.File(f.ID); ok {
		t.Fatal("file still exists on Misskey")
	}
	if got := readDir(t, mnt); len(got) != 0 {
		t.Fatalf("ReadDir = %v, want empty", got)
	}
}

func TestUnlinkRefusesFileAttachedToNote(t *testing.T) {
	mnt, fake := mountFake(t)
	f := fake.AddFile("a.jpg", nil, []byte("a"))
	fake.AttachToNote(f.ID)

	err := os.Remove(filepath.Join(mnt, "a.jpg"))

	wantErrno(t, "Remove", err, syscall.EPERM)
	remoteFile(t, fake, f.ID)
}

func TestUnlinkRefusesFileAttachedToChat(t *testing.T) {
	mnt, fake := mountFake(t)
	f := fake.AddFile("a.jpg", nil, []byte("a"))
	fake.AttachToChat(f.ID)

	err := os.Remove(filepath.Join(mnt, "a.jpg"))

	wantErrno(t, "Remove", err, syscall.EPERM)
	remoteFile(t, fake, f.ID)
}

func TestUnlinkRefusesAvatarAndBanner(t *testing.T) {
	mnt, fake := mountFake(t)
	avatar := fake.AddFile("avatar.png", nil, []byte("avatar"))
	banner := fake.AddFile("banner.png", nil, []byte("banner"))
	fake.SetAvatar(avatar.ID)
	fake.SetBanner(banner.ID)

	for _, name := range []string{"avatar.png", "banner.png"} {
		err := os.Remove(filepath.Join(mnt, name))
		wantErrno(t, "Remove "+name, err, syscall.EPERM)
	}
	remoteFile(t, fake, avatar.ID)
	remoteFile(t, fake, banner.ID)
}

func TestUnlinkRefusesWhenProtectionCheckFails(t *testing.T) {
	for _, endpoint := range []string{"drive/files/attached-notes", "drive/files/attached-chat-messages", "i"} {
		t.Run(endpoint, func(t *testing.T) {
			mnt, fake := mountFake(t)
			f := fake.AddFile("a.jpg", nil, []byte("a"))
			fake.FailNext(endpoint, 1, 400, "ACCESS_DENIED")

			err := os.Remove(filepath.Join(mnt, "a.jpg"))

			wantErrno(t, "Remove", err, syscall.EIO)
			remoteFile(t, fake, f.ID)
		})
	}
}

func TestUnlinkOfShiftedNameDoesNotDeleteAnotherFile(t *testing.T) {
	mnt, fake, _, second := mountWithShiftedNames(t)

	err := os.Remove(filepath.Join(mnt, "cat.jpg"))

	wantErrno(t, "Remove", err, syscall.ENOENT)
	remoteFile(t, fake, second.ID)
}

func TestRemoveAllKeepsAttachedFileAndItsFolder(t *testing.T) {
	mnt, fake := mountFake(t)
	pics := fake.AddFolder("pics", nil)
	attached := fake.AddFile("attached.jpg", &pics.ID, []byte("attached"))
	loose := fake.AddFile("loose.jpg", &pics.ID, []byte("loose"))
	fake.AttachToNote(attached.ID)

	if err := os.RemoveAll(filepath.Join(mnt, "pics")); err == nil {
		t.Fatal("RemoveAll succeeded, want an error")
	}

	remoteFolder(t, fake, pics.ID)
	remoteFile(t, fake, attached.ID)
	if _, _, ok := fake.File(loose.ID); ok {
		t.Fatal("unattached file still exists on Misskey")
	}
}

func TestProtectionStopsAtFirstAttachment(t *testing.T) {
	mnt, fake := mountFake(t)
	f := fake.AddFile("a.jpg", nil, []byte("a"))
	fake.AttachToNote(f.ID)

	err := os.Remove(filepath.Join(mnt, "a.jpg"))

	wantErrno(t, "Remove", err, syscall.EPERM)
	if n := fake.Calls("drive/files/attached-chat-messages") + fake.Calls("i"); n != 0 {
		t.Fatalf("further protection checks = %d, want 0", n)
	}
}

func TestProtectorReusesProfileFor30Seconds(t *testing.T) {
	fake := fakemisskey.New(t)
	f := fake.AddFile("a.jpg", nil, []byte("a"))
	p := newProtector(misskey.New(fake.URL(), fake.Token, misskey.WithRetry(5, time.Millisecond)))
	now := time.Now()
	p.now = func() time.Time { return now }

	if errno := p.check(t.Context(), f.ID); errno != 0 {
		t.Fatalf("check = %v, want 0", errno)
	}
	fake.SetAvatar(f.ID)
	now = now.Add(29 * time.Second)
	if errno := p.check(t.Context(), f.ID); errno != 0 {
		t.Fatalf("check within 30s = %v, want 0 from the cached profile", errno)
	}
	now = now.Add(time.Second)
	if errno := p.check(t.Context(), f.ID); errno != syscall.EPERM {
		t.Fatalf("check after 30s = %v, want EPERM", errno)
	}
	if n := fake.Calls("i"); n != 2 {
		t.Fatalf("i calls = %d, want 2", n)
	}
}

func TestInterruptedProtectionCheckRefusesWithEINTR(t *testing.T) {
	fake := fakemisskey.New(t)
	f := fake.AddFile("a.jpg", nil, []byte("a"))
	p := newProtector(misskey.New(fake.URL(), fake.Token, misskey.WithRetry(5, time.Millisecond)))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	if errno := p.check(ctx, f.ID); errno != syscall.EINTR {
		t.Fatalf("check = %v, want EINTR", errno)
	}
}
