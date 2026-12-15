package drivefs

import (
	"os"
	"testing"
	"time"

	"midrive/internal/cache"
	"midrive/internal/misskey"
	"midrive/internal/misskey/fakemisskey"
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
