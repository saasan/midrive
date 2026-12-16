package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
)

const permissions = "read:drive,write:drive,read:account"

var (
	pollInterval    = 2 * time.Second
	approvalTimeout = 10 * time.Minute
)

// callback は付けない。misskey.io の WAF は Referer に 127.0.0.1 や localhost を含む
// リクエストを 403 で拒否するため、ループバックの callback を渡すと認可画面が読み込めない。
// permission のカンマとコロンは仕様どおりそのまま残すため、url.Values は使わない。
func MiAuthURL(base, session string) string {
	return fmt.Sprintf("%s/miauth/%s?name=MiDrive&permission=%s",
		strings.TrimRight(base, "/"), session, permissions)
}

func LoginMiAuth(ctx context.Context, base string, open func(url string) error, out io.Writer) (string, error) {
	base = strings.TrimRight(base, "/")
	session := uuid.NewString()
	authURL := MiAuthURL(base, session)

	fmt.Fprintf(out, "ブラウザで次の URL を開き、MiDrive を許可してください:\n%s\n", authURL)
	if err := open(authURL); err != nil {
		fmt.Fprintln(out, "ブラウザを自動で開けませんでした。上の URL を手動で開いてください。")
	}

	ctx, cancel := context.WithTimeout(ctx, approvalTimeout)
	defer cancel()
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return "", errors.New("時間内に許可されませんでした")
			}
			return "", ctx.Err()
		case <-ticker.C:
		}
		token, approved, err := checkSession(ctx, base, session)
		if err != nil {
			return "", err
		}
		if approved {
			return token, nil
		}
	}
}

func checkSession(ctx context.Context, base, session string) (token string, approved bool, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		base+"/api/miauth/"+session+"/check", bytes.NewReader([]byte("{}")))
	if err != nil {
		return "", false, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", false, fmt.Errorf("MiAuth の確認に失敗しました: HTTP %d", resp.StatusCode)
	}
	var body struct {
		OK    bool   `json:"ok"`
		Token string `json:"token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return "", false, err
	}
	return body.Token, body.OK && body.Token != "", nil
}
