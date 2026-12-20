package drivefs

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/saasan/midrive/internal/cache"
	"github.com/saasan/midrive/internal/misskey"
	"github.com/saasan/midrive/internal/misskey/fakemisskey"
)

func mountFake(t *testing.T, mut ...func(*Options)) (mnt string, fake *fakemisskey.Server) {
	t.Helper()
	if _, err := os.Stat("/dev/fuse"); err != nil {
		t.Skip("/dev/fuse is not available")
	}
	fake = fakemisskey.New(t)
	contentCache, err := cache.NewContentCache(t.TempDir(), 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	opts := Options{
		Client:      misskey.New(fake.URL(), fake.Token, misskey.WithRetry(5, time.Millisecond)),
		Cache:       contentCache,
		ListTTL:     30 * time.Second,
		Uploads:     4,
		Downloads:   4,
		MaxFileSize: 1 << 40,
		TempDir:     t.TempDir(),
		UID:         uint32(os.Getuid()),
		GID:         uint32(os.Getgid()),
	}
	for _, m := range mut {
		m(&opts)
	}
	mnt = t.TempDir()
	server, err := Mount(mnt, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := server.Unmount(); err != nil {
			t.Errorf("unmount %s: %v", mnt, err)
		}
	})
	return mnt, fake
}

// mountWithShiftedNames は、カーネルが cat.jpg を最初のファイルとして覚えたまま、
// 一覧の取り直しで cat.jpg が二つ目のファイルを指すようになった状態を作る。
func mountWithShiftedNames(t *testing.T) (mnt string, fake *fakemisskey.Server, first, second misskey.DriveFile) {
	t.Helper()
	const ttl = 400 * time.Millisecond
	mnt, fake = mountFake(t, func(o *Options) { o.ListTTL = ttl })
	first = fake.AddFile("cat.jpg", nil, []byte("first"))
	second = fake.AddFile("cat.jpg", nil, []byte("second"))
	listedAt := time.Now()
	if _, err := os.Stat(filepath.Join(mnt, "cat (2).jpg")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(ttl / 2)
	if _, err := os.Stat(filepath.Join(mnt, "cat.jpg")); err != nil {
		t.Fatal(err)
	}
	deleteRemoteFile(t, fake, first.ID)
	time.Sleep(time.Until(listedAt.Add(ttl * 5 / 4)))
	return mnt, fake, first, second
}
