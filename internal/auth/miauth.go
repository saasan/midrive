package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/google/uuid"
)

const permissions = "read:drive,write:drive,read:account"

// permission のカンマとコロンは仕様どおりそのまま残すため、url.Values は使わない。
func MiAuthURL(base, session, callback string) string {
	return fmt.Sprintf("%s/miauth/%s?name=MiDrive&callback=%s&permission=%s",
		strings.TrimRight(base, "/"), session, url.QueryEscape(callback), permissions)
}

func LoginMiAuth(ctx context.Context, base string, open func(url string) error) (string, error) {
	base = strings.TrimRight(base, "/")
	session := uuid.NewString()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	called := make(chan struct{}, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("/callback", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprintln(w, "認証が完了しました。このウィンドウは閉じて構いません。")
		select {
		case called <- struct{}{}:
		default:
		}
	})
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	callback := "http://" + ln.Addr().String() + "/callback"
	authURL := MiAuthURL(base, session, callback)
	if err := open(authURL); err != nil {
		fmt.Fprintf(os.Stderr, "ブラウザを開けませんでした。次の URL を開いてください:\n%s\n", authURL)
	}

	select {
	case <-called:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	return checkSession(ctx, base, session)
}

func checkSession(ctx context.Context, base, session string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		base+"/api/miauth/"+session+"/check", bytes.NewReader([]byte("{}")))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("MiAuth の確認に失敗しました: HTTP %d", resp.StatusCode)
	}
	var out struct {
		OK    bool   `json:"ok"`
		Token string `json:"token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", err
	}
	if !out.OK || out.Token == "" {
		return "", errors.New("認証が許可されませんでした")
	}
	return out.Token, nil
}
