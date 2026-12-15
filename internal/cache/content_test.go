package cache

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func writeString(s string) func(context.Context, io.Writer) error {
	return func(_ context.Context, w io.Writer) error {
		_, err := io.WriteString(w, s)
		return err
	}
}

func readAll(t *testing.T, f *os.File) string {
	t.Helper()
	defer f.Close()
	b, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func newCache(t *testing.T, max int64) (*ContentCache, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "cache")
	c, err := NewContentCache(dir, max)
	if err != nil {
		t.Fatal(err)
	}
	return c, dir
}

func TestOpenFetchesOnceAndThenHits(t *testing.T) {
	c, _ := newCache(t, 1<<20)
	var calls int
	fetch := func(ctx context.Context, w io.Writer) error {
		calls++
		return writeString("hello")(ctx, w)
	}
	for i := 0; i < 2; i++ {
		f, err := c.Open(context.Background(), "abc", -1, fetch)
		if err != nil {
			t.Fatal(err)
		}
		if got := readAll(t, f); got != "hello" {
			t.Fatalf("content = %q", got)
		}
	}
	if calls != 1 {
		t.Fatalf("fetch calls = %d, want 1", calls)
	}
}

func TestConcurrentOpenFetchesOnce(t *testing.T) {
	c, _ := newCache(t, 1<<20)
	var calls atomic.Int32
	release := make(chan struct{})
	fetch := func(ctx context.Context, w io.Writer) error {
		calls.Add(1)
		<-release
		return writeString("shared")(ctx, w)
	}
	var wg sync.WaitGroup
	results := make([]string, 10)
	for i := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			f, err := c.Open(context.Background(), "id", -1, fetch)
			if err != nil {
				t.Error(err)
				return
			}
			results[i] = readAll(t, f)
		}()
	}
	time.Sleep(100 * time.Millisecond)
	close(release)
	wg.Wait()
	if n := calls.Load(); n != 1 {
		t.Fatalf("fetch calls = %d, want 1", n)
	}
	for i, r := range results {
		if r != "shared" {
			t.Fatalf("result[%d] = %q", i, r)
		}
	}
}

func TestFetchOfUnexpectedSizeLeavesNoEntry(t *testing.T) {
	c, dir := newCache(t, 1<<20)

	_, err := c.Open(context.Background(), "id", 10, writeString("short"))

	if err == nil {
		t.Fatal("expected a size mismatch error")
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("leftover files: %v", entries)
	}
	f, err := c.Open(context.Background(), "id", 5, writeString("right"))
	if err != nil {
		t.Fatal(err)
	}
	if got := readAll(t, f); got != "right" {
		t.Fatalf("content = %q", got)
	}
}

func TestFailedFetchLeavesNoEntry(t *testing.T) {
	c, dir := newCache(t, 1<<20)
	boom := errors.New("boom")
	_, err := c.Open(context.Background(), "id", -1, func(_ context.Context, w io.Writer) error {
		io.WriteString(w, "partial")
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want boom", err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 0 {
		t.Fatalf("leftover files: %v", entries)
	}
	f, err := c.Open(context.Background(), "id", -1, writeString("ok"))
	if err != nil {
		t.Fatal(err)
	}
	if got := readAll(t, f); got != "ok" {
		t.Fatalf("content = %q", got)
	}
}

func TestEvictsLeastRecentlyUsedOverLimit(t *testing.T) {
	c, dir := newCache(t, 10)
	f, err := c.Open(context.Background(), "old", -1, writeString("aaaaaa"))
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(dir, "old"), past, past); err != nil {
		t.Fatal(err)
	}
	f, err = c.Open(context.Background(), "new", -1, writeString("bbbbbb"))
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	if _, err := os.Stat(filepath.Join(dir, "old")); !os.IsNotExist(err) {
		t.Fatalf("old should be evicted, stat err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "new")); err != nil {
		t.Fatalf("new should remain: %v", err)
	}
}

func TestHitRefreshesRecencySoItSurvivesEviction(t *testing.T) {
	c, dir := newCache(t, 12)
	ctx := context.Background()
	for _, id := range []string{"a", "b"} {
		f, err := c.Open(ctx, id, -1, writeString("xxxxxx"))
		if err != nil {
			t.Fatal(err)
		}
		f.Close()
	}
	past := time.Now().Add(-time.Hour)
	os.Chtimes(filepath.Join(dir, "a"), past, past)
	os.Chtimes(filepath.Join(dir, "b"), past.Add(time.Minute), past.Add(time.Minute))
	f, err := c.Open(ctx, "a", -1, writeString("unused"))
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	f, err = c.Open(ctx, "c", -1, writeString("yyyyyy"))
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	if _, err := os.Stat(filepath.Join(dir, "b")); !os.IsNotExist(err) {
		t.Fatalf("b should be evicted, stat err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "a")); err != nil {
		t.Fatalf("a should remain: %v", err)
	}
}

func TestEntryLargerThanLimitIsStillReturned(t *testing.T) {
	c, _ := newCache(t, 3)
	f, err := c.Open(context.Background(), "big", -1, writeString("0123456789"))
	if err != nil {
		t.Fatal(err)
	}
	if got := readAll(t, f); got != "0123456789" {
		t.Fatalf("content = %q", got)
	}
}

func TestRejectsFileIDsUnsafeAsFileNames(t *testing.T) {
	c, _ := newCache(t, 1<<20)
	for _, id := range []string{"", ".", "..", "a/b", "../x"} {
		_, err := c.Open(context.Background(), id, -1, writeString("x"))
		if err == nil {
			t.Errorf("id %q accepted", id)
		}
	}
}

func TestNewContentCacheRemovesLeftoverTempFiles(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cache")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(dir, ".tmp-crashed")
	keep := filepath.Join(dir, "kept")
	os.WriteFile(stale, []byte("junk"), 0o600)
	os.WriteFile(keep, []byte("ok"), 0o600)
	if _, err := NewContentCache(dir, 100); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("stale temp file remains: %v", err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("entry removed: %v", err)
	}
}

func TestOpenedFileStaysReadableAfterEviction(t *testing.T) {
	c, _ := newCache(t, 6)
	ctx := context.Background()
	f, err := c.Open(ctx, "first", -1, writeString("aaaaaa"))
	if err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Hour)
	os.Chtimes(f.Name(), past, past)
	g, err := c.Open(ctx, "second", -1, writeString("bbbbbb"))
	if err != nil {
		t.Fatal(err)
	}
	g.Close()
	if _, err := os.Stat(filepath.Join(filepath.Dir(f.Name()), "first")); !os.IsNotExist(err) {
		t.Fatalf("first should be evicted, stat err = %v", err)
	}
	if got := readAll(t, f); !strings.HasPrefix(got, "aaaaaa") {
		t.Fatalf("content = %q", got)
	}
}

func TestCancelledFirstCallerDoesNotFailOtherWaiters(t *testing.T) {
	c, _ := newCache(t, 1<<20)
	started := make(chan struct{})
	release := make(chan struct{})
	fetch := func(ctx context.Context, w io.Writer) error {
		close(started)
		<-release
		if err := ctx.Err(); err != nil {
			return err
		}
		return writeString("shared")(ctx, w)
	}

	ctx1, cancel1 := context.WithCancel(context.Background())
	first := make(chan error, 1)
	go func() {
		_, err := c.Open(ctx1, "id", -1, fetch)
		first <- err
	}()
	<-started

	type result struct {
		content string
		err     error
	}
	second := make(chan result, 1)
	go func() {
		f, err := c.Open(context.Background(), "id", -1, fetch)
		if err != nil {
			second <- result{err: err}
			return
		}
		second <- result{content: readAll(t, f)}
	}()
	time.Sleep(100 * time.Millisecond)

	cancel1()
	select {
	case err := <-first:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("first err = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancelled caller stayed blocked")
	}

	close(release)
	r := <-second
	if r.err != nil || r.content != "shared" {
		t.Fatalf("second = %q, %v", r.content, r.err)
	}
}
