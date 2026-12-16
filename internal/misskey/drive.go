package misskey

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"time"
)

const pageSize = 100

// list は untilId で古い方へたどる。ID の昇順・降順に依存せず、
// 取得件数が pageSize に満たなければ終端とみなす。
func list[T any](ctx context.Context, c *Client, endpoint string, params map[string]any, id func(T) string) ([]T, error) {
	var all []T
	untilID := ""
	for {
		req := map[string]any{"limit": pageSize}
		for k, v := range params {
			req[k] = v
		}
		if untilID != "" {
			req["untilId"] = untilID
		}
		var page []T
		if err := c.Call(ctx, endpoint, req, &page); err != nil {
			return nil, err
		}
		all = append(all, page...)
		if len(page) < pageSize {
			return all, nil
		}
		untilID = id(page[len(page)-1])
	}
}

func (c *Client) ListFolders(ctx context.Context, parentID *string) ([]DriveFolder, error) {
	return list(ctx, c, "drive/folders", map[string]any{"folderId": parentID}, func(f DriveFolder) string { return f.ID })
}

func (c *Client) ListFiles(ctx context.Context, folderID *string) ([]DriveFile, error) {
	return list(ctx, c, "drive/files", map[string]any{"folderId": folderID}, func(f DriveFile) string { return f.ID })
}

func (c *Client) CreateFolder(ctx context.Context, name string, parentID *string) (DriveFolder, error) {
	var out DriveFolder
	err := c.Call(ctx, "drive/folders/create", map[string]any{"name": name, "parentId": parentID}, &out)
	return out, err
}

// name が nil なら名前を送らない。送るとサーバーは今の名前も検査し直し、
// 「..」などを含む既存の名前のフォルダは移動すらできなくなる。
// nil の parentId は null として必ず送る。キーを省くと Misskey は「変更なし」と解釈し、ルートへ移動できない。
func (c *Client) UpdateFolder(ctx context.Context, id string, name, parentID *string) (DriveFolder, error) {
	req := map[string]any{"folderId": id, "parentId": parentID}
	if name != nil {
		req["name"] = *name
	}
	var out DriveFolder
	err := c.Call(ctx, "drive/folders/update", req, &out)
	return out, err
}

func (c *Client) DeleteFolder(ctx context.Context, id string) error {
	return c.Call(ctx, "drive/folders/delete", map[string]any{"folderId": id}, nil)
}

// force=true を付けないと、同じ md5 の既存ファイルが返り新しいファイルが作られない。
func (c *Client) UploadFile(ctx context.Context, path, name string, folderID *string) (DriveFile, error) {
	var out DriveFile
	// 5xx では再試行しない: force=true の作成は冪等でなく、CDN の 502/504/524 は
	// サーバーがファイルを保存し終えた後にも返ってくるので、送り直すと二重にできる。
	err := c.retry(ctx, "drive/files/create", isRateLimited, func() (time.Duration, error) {
		return c.uploadOnce(ctx, path, name, folderID, &out)
	})
	return out, err
}

func (c *Client) uploadOnce(ctx context.Context, path, name string, folderID *string, out *DriveFile) (time.Duration, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()

	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	go func() {
		pw.CloseWithError(writeUploadForm(mw, f, name, folderID))
	}()

	req, err := c.newRequest(ctx, "drive/files/create", pr)
	if err != nil {
		pr.Close()
		return 0, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	wait, err := c.send(req, "drive/files/create", out)
	pr.CloseWithError(io.ErrClosedPipe)
	return wait, err
}

// フィールドはファイルより前に書く。後ろにあると Misskey はアップロードを受け付けない。
func writeUploadForm(mw *multipart.Writer, file io.Reader, name string, folderID *string) error {
	fields := [][2]string{{"name", name}, {"force", "true"}}
	if folderID != nil {
		fields = append(fields, [2]string{"folderId", *folderID})
	}
	for _, kv := range fields {
		if err := mw.WriteField(kv[0], kv[1]); err != nil {
			return err
		}
	}
	part, err := mw.CreateFormFile("file", name)
	if err != nil {
		return err
	}
	if _, err := io.Copy(part, file); err != nil {
		return err
	}
	return mw.Close()
}

// name と folderId の扱いは UpdateFolder と同じ。
func (c *Client) UpdateFile(ctx context.Context, id string, name, folderID *string) (DriveFile, error) {
	req := map[string]any{"fileId": id, "folderId": folderID}
	if name != nil {
		req["name"] = *name
	}
	var out DriveFile
	err := c.Call(ctx, "drive/files/update", req, &out)
	return out, err
}

func (c *Client) DeleteFile(ctx context.Context, id string) error {
	return c.Call(ctx, "drive/files/delete", map[string]any{"fileId": id}, nil)
}

func (c *Client) HasAttachedNotes(ctx context.Context, id string) (bool, error) {
	return c.hasAny(ctx, "drive/files/attached-notes", id)
}

func (c *Client) HasAttachedChatMessages(ctx context.Context, id string) (bool, error) {
	return c.hasAny(ctx, "drive/files/attached-chat-messages", id)
}

// limit は付けない。misskey.io は添付のないファイルに limit: 1 で問い合わせると 500 を返す。
// 既定の件数でも「1件以上あるか」の判定には足りる。
func (c *Client) hasAny(ctx context.Context, endpoint, fileID string) (bool, error) {
	var out []map[string]any
	if err := c.Call(ctx, endpoint, map[string]any{"fileId": fileID}, &out); err != nil {
		return false, err
	}
	return len(out) > 0, nil
}

func (c *Client) I(ctx context.Context) (User, error) {
	var out User
	err := c.Call(ctx, "i", nil, &out)
	return out, err
}

func (c *Client) Drive(ctx context.Context) (DriveInfo, error) {
	var out DriveInfo
	err := c.Call(ctx, "drive", nil, &out)
	return out, err
}

func (c *Client) Meta(ctx context.Context) (Meta, error) {
	var out Meta
	err := c.Call(ctx, "meta", nil, &out)
	return out, err
}

var errDownloadStalled = errors.New("misskey: download stalled")

// Bearer を付けない: url は外部ストレージ (CDN) を指すことがあり、トークンを送ってはならない。
func (c *Client) Download(ctx context.Context, url string, w io.Writer) error {
	return c.retry(ctx, url, isRetryable, func() (time.Duration, error) {
		return c.downloadOnce(ctx, url, w)
	})
}

// 本文が downloadIdle の間届かなければ打ち切る。呼び出し側の ctx は共有の取得のため
// 取り消されないので、止まった接続を待ち続けないようにする。
func (c *Client) downloadOnce(ctx context.Context, url string, w io.Writer) (time.Duration, error) {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, err
	}
	return c.roundTrip(req, func(body io.Reader) error {
		idle := time.AfterFunc(c.downloadIdle, func() { cancel(errDownloadStalled) })
		defer idle.Stop()
		_, err := io.Copy(w, &idleReader{r: body, idle: idle, timeout: c.downloadIdle})
		if err != nil {
			if cause := context.Cause(ctx); errors.Is(cause, errDownloadStalled) {
				err = cause
			}
			return fmt.Errorf("misskey: download %s: %w", url, err)
		}
		return nil
	})
}

type idleReader struct {
	r       io.Reader
	idle    *time.Timer
	timeout time.Duration
}

func (r *idleReader) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	if n > 0 {
		r.idle.Reset(r.timeout)
	}
	return n, err
}
