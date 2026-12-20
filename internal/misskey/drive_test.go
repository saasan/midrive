package misskey_test

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/saasan/midrive/internal/misskey"
	"github.com/saasan/midrive/internal/misskey/fakemisskey"
)

func newClient(t *testing.T) (*misskey.Client, *fakemisskey.Server) {
	t.Helper()
	srv := fakemisskey.New(t)
	return misskey.New(srv.URL(), srv.Token, misskey.WithRetry(5, time.Millisecond)), srv
}

func writeTemp(t *testing.T, content []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "upload.bin")
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestListFilesFollowsPagination(t *testing.T) {
	c, srv := newClient(t)
	for i := 0; i < 250; i++ {
		srv.AddFile(fmt.Sprintf("f%03d.txt", i), nil, []byte("x"))
	}

	files, err := c.ListFiles(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 250 {
		t.Fatalf("got %d files, want 250", len(files))
	}
	seen := map[string]bool{}
	for _, f := range files {
		if seen[f.ID] {
			t.Fatalf("duplicate file %s", f.ID)
		}
		seen[f.ID] = true
	}
}

func TestListFoldersFollowsPaginationWithinParent(t *testing.T) {
	c, srv := newClient(t)
	parent := srv.AddFolder("parent", nil)
	for i := 0; i < 150; i++ {
		srv.AddFolder(fmt.Sprintf("d%03d", i), &parent.ID)
	}

	inParent, err := c.ListFolders(context.Background(), &parent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(inParent) != 150 {
		t.Fatalf("got %d folders in parent, want 150", len(inParent))
	}
	root, err := c.ListFolders(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(root) != 1 || root[0].Name != "parent" {
		t.Fatalf("root folders = %+v", root)
	}
}

func TestUploadFileAlwaysForcesNewFile(t *testing.T) {
	c, srv := newClient(t)
	path := writeTemp(t, []byte("same content"))

	a, err := c.UploadFile(context.Background(), path, "a.txt", nil)
	if err != nil {
		t.Fatal(err)
	}
	b, err := c.UploadFile(context.Background(), path, "a.txt", nil)
	if err != nil {
		t.Fatal(err)
	}
	if a.ID == b.ID {
		t.Fatalf("same content uploaded twice returned one file %s", a.ID)
	}
	for _, req := range srv.Requests("drive/files/create") {
		if req["force"] != "true" {
			t.Fatalf("force = %v, want \"true\"", req["force"])
		}
	}
}

func TestUploadFileOmitsFolderIDAtRootAndSendsItInFolder(t *testing.T) {
	c, srv := newClient(t)
	folder := srv.AddFolder("dir", nil)
	path := writeTemp(t, []byte("x"))

	if _, err := c.UploadFile(context.Background(), path, "root.txt", nil); err != nil {
		t.Fatal(err)
	}
	in, err := c.UploadFile(context.Background(), path, "in.txt", &folder.ID)
	if err != nil {
		t.Fatal(err)
	}

	reqs := srv.Requests("drive/files/create")
	if _, ok := reqs[0]["folderId"]; ok {
		t.Fatalf("root upload sent folderId: %v", reqs[0])
	}
	if reqs[1]["folderId"] != folder.ID {
		t.Fatalf("folderId = %v, want %s", reqs[1]["folderId"], folder.ID)
	}
	if in.FolderID == nil || *in.FolderID != folder.ID {
		t.Fatalf("uploaded file FolderID = %v", in.FolderID)
	}
}

func TestUpdateFileToRootSendsExplicitNull(t *testing.T) {
	c, srv := newClient(t)
	folder := srv.AddFolder("dir", nil)
	f := srv.AddFile("cat.jpg", &folder.ID, []byte("x"))

	moved, err := c.UpdateFile(context.Background(), f.ID, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if moved.FolderID != nil {
		t.Fatalf("FolderID = %v, want nil", *moved.FolderID)
	}
	got, _, _ := srv.File(f.ID)
	if got.FolderID != nil {
		t.Fatalf("server-side FolderID = %v, want nil", *got.FolderID)
	}
	req := srv.Requests("drive/files/update")[0]
	if v, ok := req["folderId"]; !ok || v != nil {
		t.Fatalf("folderId in request = %v (present=%v), want explicit null", v, ok)
	}
}

func TestUpdateFolderToRootSendsExplicitNull(t *testing.T) {
	c, srv := newClient(t)
	outer := srv.AddFolder("outer", nil)
	inner := srv.AddFolder("inner", &outer.ID)

	moved, err := c.UpdateFolder(context.Background(), inner.ID, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if moved.ParentID != nil {
		t.Fatalf("ParentID = %v, want nil", *moved.ParentID)
	}
	got, _ := srv.Folder(inner.ID)
	if got.ParentID != nil {
		t.Fatalf("server-side ParentID = %v, want nil", *got.ParentID)
	}
	req := srv.Requests("drive/folders/update")[0]
	if v, ok := req["parentId"]; !ok || v != nil {
		t.Fatalf("parentId in request = %v (present=%v), want explicit null", v, ok)
	}
}

func TestUpdateFileAndFolderOmitNameWhenUnchanged(t *testing.T) {
	c, srv := newClient(t)
	dst := srv.AddFolder("dst", nil)
	f := srv.AddFile("a..b", nil, []byte("x"))
	d := srv.AddFolder("c..d", nil)
	ctx := context.Background()

	if _, err := c.UpdateFile(ctx, f.ID, nil, &dst.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := c.UpdateFolder(ctx, d.ID, nil, &dst.ID); err != nil {
		t.Fatal(err)
	}

	for _, endpoint := range []string{"drive/files/update", "drive/folders/update"} {
		if v, ok := srv.Requests(endpoint)[0]["name"]; ok {
			t.Fatalf("%s sent name %v, want it omitted", endpoint, v)
		}
	}
	if got, _, _ := srv.File(f.ID); got.Name != "a..b" {
		t.Fatalf("file name = %q", got.Name)
	}
	if got, _ := srv.Folder(d.ID); got.Name != "c..d" {
		t.Fatalf("folder name = %q", got.Name)
	}
}

func TestUploadFileRetriesWithFreshBody(t *testing.T) {
	c, srv := newClient(t)
	content := bytes.Repeat([]byte("payload"), 1000)
	path := writeTemp(t, content)
	srv.FailNext("drive/files/create", 1, 429, "RATE_LIMIT_EXCEEDED")

	f, err := c.UploadFile(context.Background(), path, "p.bin", nil)
	if err != nil {
		t.Fatal(err)
	}
	_, got, ok := srv.File(f.ID)
	if !ok || !bytes.Equal(got, content) {
		t.Fatalf("server content mismatch: ok=%v len=%d want %d", ok, len(got), len(content))
	}
	if n := srv.Calls("drive/files/create"); n != 2 {
		t.Fatalf("calls = %d, want 2", n)
	}
}

func TestUploadFileReportsNoFreeSpace(t *testing.T) {
	c, srv := newClient(t)
	srv.SetCapacity(3)

	_, err := c.UploadFile(context.Background(), writeTemp(t, []byte("too large")), "big.bin", nil)
	if !misskey.IsCode(err, "NO_FREE_SPACE") {
		t.Fatalf("err = %v, want NO_FREE_SPACE", err)
	}
}

func TestHasAttachedNotes(t *testing.T) {
	c, srv := newClient(t)
	attached := srv.AddFile("a.jpg", nil, []byte("a"))
	plain := srv.AddFile("b.jpg", nil, []byte("b"))
	srv.AttachToNote(attached.ID)

	for _, tc := range []struct {
		id   string
		want bool
	}{{attached.ID, true}, {plain.ID, false}} {
		got, err := c.HasAttachedNotes(context.Background(), tc.id)
		if err != nil || got != tc.want {
			t.Fatalf("HasAttachedNotes(%s) = %v, %v; want %v", tc.id, got, err, tc.want)
		}
	}
}

func TestHasAttachedChatMessages(t *testing.T) {
	c, srv := newClient(t)
	attached := srv.AddFile("a.jpg", nil, []byte("a"))
	plain := srv.AddFile("b.jpg", nil, []byte("b"))
	srv.AttachToChat(attached.ID)

	for _, tc := range []struct {
		id   string
		want bool
	}{{attached.ID, true}, {plain.ID, false}} {
		got, err := c.HasAttachedChatMessages(context.Background(), tc.id)
		if err != nil || got != tc.want {
			t.Fatalf("HasAttachedChatMessages(%s) = %v, %v; want %v", tc.id, got, err, tc.want)
		}
	}
}

func TestDeleteFolderWithChildrenReturnsCode(t *testing.T) {
	c, srv := newClient(t)
	folder := srv.AddFolder("full", nil)
	srv.AddFile("a.txt", &folder.ID, []byte("a"))

	err := c.DeleteFolder(context.Background(), folder.ID)
	if !misskey.IsCode(err, "HAS_CHILD_FILES_OR_FOLDERS") {
		t.Fatalf("err = %v, want HAS_CHILD_FILES_OR_FOLDERS", err)
	}
}

func TestDeleteFileAndEmptyFolderRemoveThem(t *testing.T) {
	c, srv := newClient(t)
	folder := srv.AddFolder("empty", nil)
	f := srv.AddFile("a.txt", nil, []byte("a"))

	if err := c.DeleteFile(context.Background(), f.ID); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteFolder(context.Background(), folder.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := srv.File(f.ID); ok {
		t.Fatal("file still exists")
	}
	if _, ok := srv.Folder(folder.ID); ok {
		t.Fatal("folder still exists")
	}
}

func TestCreateFolderAndUpdateFolderRename(t *testing.T) {
	c, _ := newClient(t)
	ctx := context.Background()

	f, err := c.CreateFolder(ctx, "new", nil)
	if err != nil {
		t.Fatal(err)
	}
	newName := "renamed"
	renamed, err := c.UpdateFolder(ctx, f.ID, &newName, nil)
	if err != nil {
		t.Fatal(err)
	}
	if renamed.Name != "renamed" || renamed.ID != f.ID {
		t.Fatalf("renamed = %+v", renamed)
	}
}

func TestAccountInfoEndpoints(t *testing.T) {
	c, srv := newClient(t)
	srv.SetCapacity(1000)
	srv.SetMaxFileSize(500)
	srv.AddFile("a", nil, []byte("12345"))
	avatar := srv.AddFile("avatar", nil, []byte("a"))
	srv.SetAvatar(avatar.ID)
	ctx := context.Background()

	me, err := c.I(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if me.Username == "" || me.AvatarID == nil || *me.AvatarID != avatar.ID || me.BannerID != nil {
		t.Fatalf("I = %+v", me)
	}
	d, err := c.Drive(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if d.Capacity != 1000 || d.Usage != 6 {
		t.Fatalf("Drive = %+v", d)
	}
	m, err := c.Meta(ctx)
	if err != nil || m.MaxFileSize != 500 {
		t.Fatalf("Meta = %+v, %v", m, err)
	}
}

func TestWrongTokenIsRejectedAsCredentialRequired(t *testing.T) {
	srv := fakemisskey.New(t)
	c := misskey.New(srv.URL(), "wrong")

	_, err := c.I(context.Background())
	if !misskey.IsCode(err, "CREDENTIAL_REQUIRED") {
		t.Fatalf("err = %v, want CREDENTIAL_REQUIRED", err)
	}
}

func TestDownloadReturnsContent(t *testing.T) {
	c, srv := newClient(t)
	f := srv.AddFile("a.txt", nil, []byte("hello"))

	var buf bytes.Buffer
	if err := c.Download(context.Background(), f.URL, &buf); err != nil {
		t.Fatal(err)
	}
	if buf.String() != "hello" {
		t.Fatalf("got %q", buf.String())
	}
	if n := srv.Calls("files/" + f.ID); n != 1 {
		t.Fatalf("download calls = %d, want 1", n)
	}
}

func TestDownloadFailsWhenBodyEndsBeforeContentLength(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "10")
		_, _ = w.Write([]byte("short"))
	}))
	t.Cleanup(ts.Close)
	c := misskey.New(ts.URL, "tok", misskey.WithRetry(1, time.Millisecond))

	if err := c.Download(context.Background(), ts.URL+"/f", &bytes.Buffer{}); err == nil {
		t.Fatal("expected an error for a truncated body")
	}
}

func TestDownloadRetriesRateLimitWithoutDuplicatingBytes(t *testing.T) {
	c, srv := newClient(t)
	f := srv.AddFile("a.txt", nil, []byte("hello"))
	srv.FailNext("files/"+f.ID, 1, 429, "RATE_LIMIT_EXCEEDED")

	var buf bytes.Buffer
	if err := c.Download(context.Background(), f.URL, &buf); err != nil {
		t.Fatal(err)
	}
	if buf.String() != "hello" {
		t.Fatalf("got %q", buf.String())
	}
}

func TestDownloadDoesNotSendBearerToken(t *testing.T) {
	var auth string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte("hello"))
	}))
	t.Cleanup(ts.Close)
	c := misskey.New(ts.URL, "secret")

	if err := c.Download(context.Background(), ts.URL+"/files/x", &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if auth != "" {
		t.Fatalf("download carried Authorization %q", auth)
	}
}

func TestMiAuthCheckReturnsTokenOnceApproved(t *testing.T) {
	srv := fakemisskey.New(t)
	c := misskey.New(srv.URL(), "")
	var out struct {
		OK    bool   `json:"ok"`
		Token string `json:"token"`
	}

	if err := c.Call(context.Background(), "miauth/s1/check", nil, &out); err != nil || out.OK {
		t.Fatalf("before approval: %+v, %v", out, err)
	}
	srv.ApproveMiAuth("s1", "secret-token")
	if err := c.Call(context.Background(), "miauth/s1/check", nil, &out); err != nil || !out.OK || out.Token != "secret-token" {
		t.Fatalf("after approval: %+v, %v", out, err)
	}
}

func TestUploadFileDoesNotRetryServerErrors(t *testing.T) {
	c, srv := newClient(t)
	srv.FailNext("drive/files/create", 1, 502, "")

	_, err := c.UploadFile(context.Background(), writeTemp(t, []byte("x")), "a.txt", nil)
	if err == nil {
		t.Fatal("expected error")
	}
	if n := srv.Calls("drive/files/create"); n != 1 {
		t.Fatalf("calls = %d, want 1 (a retry could store the file twice)", n)
	}
}
