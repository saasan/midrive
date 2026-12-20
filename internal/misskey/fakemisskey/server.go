// Package fakemisskey は Misskey のドライブ API をメモリ上で再現するテスト用サーバー。
package fakemisskey

import (
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/saasan/midrive/internal/misskey"
)

type Server struct {
	// Token と違う Bearer は 401 CREDENTIAL_REQUIRED になる。
	Token string

	ts *httptest.Server

	mu          sync.Mutex
	seq         int
	files       map[string]*fileEntry
	folders     map[string]misskey.DriveFolder
	notes       map[string]bool
	chats       map[string]bool
	avatarID    *string
	bannerID    *string
	capacity    int64
	maxFileSize int64
	miauth      map[string]string
	failures    map[string][]failure
	requests    map[string][]map[string]any
	calls       map[string]int
}

type fileEntry struct {
	file    misskey.DriveFile
	content []byte
	served  []byte
}

type failure struct {
	status int
	code   string
}

func New(t testing.TB) *Server {
	s := &Server{
		Token:       "test-token",
		files:       map[string]*fileEntry{},
		folders:     map[string]misskey.DriveFolder{},
		notes:       map[string]bool{},
		chats:       map[string]bool{},
		capacity:    1 << 40,
		maxFileSize: 1 << 40,
		miauth:      map[string]string{},
		failures:    map[string][]failure{},
		requests:    map[string][]map[string]any{},
		calls:       map[string]int{},
	}
	s.ts = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.ts.Close)
	return s
}

func (s *Server) URL() string { return s.ts.URL }

// 呼び出し側が同じ ID 形式を前提にしないよう、ID は採番順に昇順の固定長文字列にする。
func (s *Server) nextID(prefix string) string {
	s.seq++
	return fmt.Sprintf("%s%08d", prefix, s.seq)
}

func (s *Server) AddFolder(name string, parentID *string) misskey.DriveFolder {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := misskey.DriveFolder{ID: s.nextID("d"), CreatedAt: time.Now().UTC(), Name: name, ParentID: parentID}
	s.folders[f.ID] = f
	return f
}

func (s *Server) AddFile(name string, folderID *string, content []byte) misskey.DriveFile {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.addFileLocked(name, folderID, content)
}

func (s *Server) addFileLocked(name string, folderID *string, content []byte) misskey.DriveFile {
	sum := md5.Sum(content)
	id := s.nextID("f")
	f := misskey.DriveFile{
		ID:           id,
		CreatedAt:    time.Now().UTC(),
		Name:         name,
		Type:         "application/octet-stream",
		MD5:          hex.EncodeToString(sum[:]),
		Size:         int64(len(content)),
		URL:          s.ts.URL + "/files/" + id,
		ThumbnailURL: s.ts.URL + "/thumbnail/" + id,
		FolderID:     folderID,
	}
	s.files[id] = &fileEntry{file: f, content: append([]byte(nil), content...)}
	return f
}

// ServeTransformed は id のダウンロードで、記録上の中身の代わりに content を返すようにする。
// CDN が画像を最適化して、サイズも中身も API の記録と違うものを返す状況を再現する。
func (s *Server) ServeTransformed(id string, content []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.files[id].served = append([]byte(nil), content...)
}

func (s *Server) File(id string) (misskey.DriveFile, []byte, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.files[id]
	if !ok {
		return misskey.DriveFile{}, nil, false
	}
	return e.file, append([]byte(nil), e.content...), true
}

func (s *Server) Folder(id string) (misskey.DriveFolder, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.folders[id]
	return f, ok
}

func (s *Server) AttachToNote(fileID string) { s.setFlag(s.notes, fileID) }
func (s *Server) AttachToChat(fileID string) { s.setFlag(s.chats, fileID) }

func (s *Server) setFlag(m map[string]bool, id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m[id] = true
}

func (s *Server) SetAvatar(fileID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.avatarID = &fileID
}

func (s *Server) SetBanner(fileID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bannerID = &fileID
}

func (s *Server) SetCapacity(bytes int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.capacity = bytes
}

func (s *Server) SetMaxFileSize(bytes int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.maxFileSize = bytes
}

func (s *Server) ApproveMiAuth(session, token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.miauth[session] = token
}

// FailNext は endpoint への次の n 回のリクエストを status と code のエラーにする。
func (s *Server) FailNext(endpoint string, n, status int, code string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := 0; i < n; i++ {
		s.failures[endpoint] = append(s.failures[endpoint], failure{status, code})
	}
}

// Requests は endpoint が受け取った JSON ボディ、または multipart のテキストフィールドを返す。
func (s *Server) Requests(endpoint string) []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]map[string]any(nil), s.requests[endpoint]...)
}

// Calls は FailNext で失敗させたものも含めて数える。ファイル中身の取得は "files/<id>"。
func (s *Server) Calls(endpoint string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls[endpoint]
}

type apiError struct {
	status int
	code   string
	msg    string
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/files/") {
		s.serveContent(w, strings.TrimPrefix(r.URL.Path, "/"))
		return
	}
	endpoint, ok := strings.CutPrefix(r.URL.Path, "/api/")
	if !ok || r.Method != http.MethodPost {
		http.NotFound(w, r)
		return
	}
	body, upload, err := s.readBody(r)
	if err != nil {
		writeError(w, apiError{400, "INVALID_PARAM", err.Error()})
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls[endpoint]++
	s.requests[endpoint] = append(s.requests[endpoint], body)
	if q := s.failures[endpoint]; len(q) > 0 {
		s.failures[endpoint] = q[1:]
		writeError(w, apiError{q[0].status, q[0].code, "injected failure"})
		return
	}

	isMiAuth := strings.HasPrefix(endpoint, "miauth/")
	if !isMiAuth && r.Header.Get("Authorization") != "Bearer "+s.Token {
		writeError(w, apiError{401, "CREDENTIAL_REQUIRED", "Credential required."})
		return
	}
	out, apiErr := s.dispatch(endpoint, body, upload)
	if apiErr != nil {
		writeError(w, *apiErr)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

func (s *Server) serveContent(w http.ResponseWriter, endpoint string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls[endpoint]++
	if q := s.failures[endpoint]; len(q) > 0 {
		s.failures[endpoint] = q[1:]
		writeError(w, apiError{q[0].status, q[0].code, "injected failure"})
		return
	}
	e, ok := s.files[strings.TrimPrefix(endpoint, "files/")]
	if !ok {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	body := e.content
	if e.served != nil {
		body = e.served
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	_, _ = w.Write(body)
}

func (s *Server) readBody(r *http.Request) (fields map[string]any, upload []byte, err error) {
	fields = map[string]any{}
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		if err := r.ParseMultipartForm(32 << 20); err != nil {
			return nil, nil, err
		}
		for k, v := range r.MultipartForm.Value {
			fields[k] = v[0]
		}
		if fhs := r.MultipartForm.File["file"]; len(fhs) > 0 {
			f, err := fhs[0].Open()
			if err != nil {
				return nil, nil, err
			}
			defer f.Close()
			if upload, err = io.ReadAll(f); err != nil {
				return nil, nil, err
			}
		}
		return fields, upload, nil
	}
	data, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, nil, err
	}
	if len(data) > 0 {
		if err := json.Unmarshal(data, &fields); err != nil {
			return nil, nil, err
		}
	}
	return fields, nil, nil
}

func writeError(w http.ResponseWriter, e apiError) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(e.status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]any{"code": e.code, "message": e.msg, "id": "00000000-0000-4000-8000-000000000000"},
	})
}

func (s *Server) dispatch(endpoint string, body map[string]any, upload []byte) (any, *apiError) {
	if session, ok := strings.CutPrefix(endpoint, "miauth/"); ok {
		return s.miAuthCheck(strings.TrimSuffix(session, "/check")), nil
	}
	switch endpoint {
	case "drive/folders":
		return s.listFolders(body), nil
	case "drive/files":
		return s.listFiles(body), nil
	case "drive/folders/create":
		return s.createFolder(body)
	case "drive/folders/update":
		return s.updateFolder(body)
	case "drive/folders/delete":
		return s.deleteFolder(body)
	case "drive/files/create":
		return s.createFile(body, upload)
	case "drive/files/update":
		return s.updateFile(body)
	case "drive/files/delete":
		return s.deleteFile(body)
	case "drive/files/attached-notes":
		// misskey.io は添付のないファイルに limit: 1 で問い合わせると 500 を返す。
		if limit, _ := body["limit"].(float64); limit == 1 && !s.notes[fileIDOf(body)] {
			return nil, &apiError{500, "INTERNAL_ERROR", "Internal error occurred."}
		}
		return s.attached(s.notes, body)
	case "drive/files/attached-chat-messages":
		return s.attached(s.chats, body)
	case "i":
		return map[string]any{"id": "u00000001", "username": "tester", "avatarId": s.avatarID, "bannerId": s.bannerID}, nil
	case "drive":
		return map[string]any{"capacity": s.capacity, "usage": s.usage()}, nil
	case "meta":
		return map[string]any{"maxFileSize": s.maxFileSize}, nil
	}
	return nil, &apiError{404, "NO_SUCH_ENDPOINT", endpoint}
}

func (s *Server) miAuthCheck(session string) any {
	if token, ok := s.miauth[session]; ok {
		return map[string]any{"ok": true, "token": token}
	}
	return map[string]any{"ok": false}
}

func (s *Server) usage() int64 {
	var total int64
	for _, e := range s.files {
		total += e.file.Size
	}
	return total
}

// キーの有無を区別する: 無ければ「変更なし」、null ならルート。
func optionalID(body map[string]any, key string) (id *string, present bool) {
	v, present := body[key]
	if !present {
		return nil, false
	}
	if str, ok := v.(string); ok {
		return &str, true
	}
	return nil, true
}

func sameID(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// 新しい順 (ID 降順) に並べ、untilId より古いものを limit 件返す。
func page(ids []string, body map[string]any) []string {
	sort.Sort(sort.Reverse(sort.StringSlice(ids)))
	if until, ok := body["untilId"].(string); ok {
		i := sort.Search(len(ids), func(i int) bool { return ids[i] < until })
		ids = ids[i:]
	}
	if limit, ok := body["limit"].(float64); ok && int(limit) < len(ids) {
		ids = ids[:int(limit)]
	}
	return ids
}

func (s *Server) listFolders(body map[string]any) any {
	parent, _ := optionalID(body, "folderId")
	var ids []string
	for id, f := range s.folders {
		if sameID(f.ParentID, parent) {
			ids = append(ids, id)
		}
	}
	out := []misskey.DriveFolder{}
	for _, id := range page(ids, body) {
		out = append(out, s.folders[id])
	}
	return out
}

func (s *Server) listFiles(body map[string]any) any {
	folder, _ := optionalID(body, "folderId")
	var ids []string
	for id, e := range s.files {
		if sameID(e.file.FolderID, folder) {
			ids = append(ids, id)
		}
	}
	out := []misskey.DriveFile{}
	for _, id := range page(ids, body) {
		out = append(out, s.files[id].file)
	}
	return out
}

func (s *Server) createFolder(body map[string]any) (any, *apiError) {
	parent, _ := optionalID(body, "parentId")
	if parent != nil {
		if _, ok := s.folders[*parent]; !ok {
			return nil, &apiError{404, "NO_SUCH_FOLDER", "Parent folder not found."}
		}
	}
	name, _ := body["name"].(string)
	f := misskey.DriveFolder{ID: s.nextID("d"), CreatedAt: time.Now().UTC(), Name: name, ParentID: parent}
	s.folders[f.ID] = f
	return f, nil
}

func (s *Server) updateFolder(body map[string]any) (any, *apiError) {
	id, _ := body["folderId"].(string)
	f, ok := s.folders[id]
	if !ok {
		return nil, &apiError{404, "NO_SUCH_FOLDER", "Folder not found."}
	}
	if name, ok := body["name"].(string); ok {
		f.Name = name
	}
	if parent, present := optionalID(body, "parentId"); present {
		if parent != nil {
			if _, ok := s.folders[*parent]; !ok {
				return nil, &apiError{404, "NO_SUCH_PARENT_FOLDER", "Parent folder not found."}
			}
		}
		f.ParentID = parent
	}
	s.folders[id] = f
	return f, nil
}

func (s *Server) deleteFolder(body map[string]any) (any, *apiError) {
	id, _ := body["folderId"].(string)
	if _, ok := s.folders[id]; !ok {
		return nil, &apiError{404, "NO_SUCH_FOLDER", "Folder not found."}
	}
	for _, f := range s.folders {
		if f.ParentID != nil && *f.ParentID == id {
			return nil, &apiError{400, "HAS_CHILD_FILES_OR_FOLDERS", "Folder has child files or folders."}
		}
	}
	for _, e := range s.files {
		if e.file.FolderID != nil && *e.file.FolderID == id {
			return nil, &apiError{400, "HAS_CHILD_FILES_OR_FOLDERS", "Folder has child files or folders."}
		}
	}
	delete(s.folders, id)
	return struct{}{}, nil
}

func (s *Server) createFile(body map[string]any, content []byte) (any, *apiError) {
	name, _ := body["name"].(string)
	folder, _ := optionalID(body, "folderId")
	if folder != nil {
		if _, ok := s.folders[*folder]; !ok {
			return nil, &apiError{404, "NO_SUCH_FOLDER", "Folder not found."}
		}
	}
	if body["force"] != "true" {
		sum := md5.Sum(content)
		for _, e := range s.files {
			if e.file.MD5 == hex.EncodeToString(sum[:]) {
				return e.file, nil
			}
		}
	}
	if s.usage()+int64(len(content)) > s.capacity {
		return nil, &apiError{400, "NO_FREE_SPACE", "No free space."}
	}
	if int64(len(content)) > s.maxFileSize {
		return nil, &apiError{400, "INVALID_FILE_NAME_OR_TOO_LARGE", "File too large."}
	}
	return s.addFileLocked(name, folder, content), nil
}

func (s *Server) updateFile(body map[string]any) (any, *apiError) {
	id, _ := body["fileId"].(string)
	e, ok := s.files[id]
	if !ok {
		return nil, &apiError{404, "NO_SUCH_FILE", "File not found."}
	}
	if name, ok := body["name"].(string); ok {
		e.file.Name = name
	}
	if folder, present := optionalID(body, "folderId"); present {
		if folder != nil {
			if _, ok := s.folders[*folder]; !ok {
				return nil, &apiError{404, "NO_SUCH_FOLDER", "Folder not found."}
			}
		}
		e.file.FolderID = folder
	}
	return e.file, nil
}

func (s *Server) deleteFile(body map[string]any) (any, *apiError) {
	id, _ := body["fileId"].(string)
	if _, ok := s.files[id]; !ok {
		return nil, &apiError{404, "NO_SUCH_FILE", "File not found."}
	}
	delete(s.files, id)
	return struct{}{}, nil
}

func fileIDOf(body map[string]any) string {
	id, _ := body["fileId"].(string)
	return id
}

func (s *Server) attached(m map[string]bool, body map[string]any) (any, *apiError) {
	id := fileIDOf(body)
	if _, ok := s.files[id]; !ok {
		return nil, &apiError{404, "NO_SUCH_FILE", "File not found."}
	}
	if m[id] {
		return []map[string]any{{"id": "attached-" + id}}, nil
	}
	return []map[string]any{}, nil
}
