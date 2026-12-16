package misskey

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type Client struct {
	baseURL     string
	host        string
	token       string
	httpClient  *http.Client
	maxAttempts int
	retryBase   time.Duration
	// slowWait を超える再試行待ちはログに出す。
	slowWait time.Duration
	// レート制限の解除が maxRateLimitWait より先なら、待たずに失敗させる。Misskey の制限は
	// 1 時間単位の固定枠で数十分待たされることがあり、その間 FUSE の操作が返らないと
	// ファイルマネージャーは中断もできずに固まる。
	maxRateLimitWait time.Duration
	logf             func(format string, args ...any)
	downloadIdle     time.Duration
}

type Option func(*Client)

func WithHTTPClient(h *http.Client) Option {
	return func(c *Client) { c.httpClient = h }
}

func WithRetry(maxAttempts int, base time.Duration) Option {
	return func(c *Client) {
		c.maxAttempts = maxAttempts
		c.retryBase = base
	}
}

// 全体の Timeout は付けない: 最大 500 MB のアップロードやダウンロードが
// 途中で打ち切られるため。代わりに接続と応答待ちだけを区切る。
func newDefaultHTTPClient() *http.Client {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.DialContext = (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	t.TLSHandshakeTimeout = 10 * time.Second
	t.ResponseHeaderTimeout = 120 * time.Second
	return &http.Client{Transport: t}
}

func New(host, token string, opts ...Option) *Client {
	base := host
	if !strings.Contains(host, "://") {
		base = "https://" + host
	}
	base = strings.TrimRight(base, "/")
	c := &Client{
		baseURL:          base,
		host:             host,
		token:            token,
		httpClient:       newDefaultHTTPClient(),
		maxAttempts:      5,
		retryBase:        time.Second,
		slowWait:         5 * time.Second,
		maxRateLimitWait: 5 * time.Second,
		logf:             log.Printf,
		downloadIdle:     60 * time.Second,
	}
	if u, err := url.Parse(base); err == nil {
		c.host = u.Host
	}
	for _, o := range opts {
		o(c)
	}
	return c
}

func (c *Client) Host() string { return c.host }

// Call は 429 と 5xx だけを再試行する。ネットワークエラーは再試行しない:
// 書き込み系 API (drive/files/create など) を二重に実行する危険があるため。
func (c *Client) Call(ctx context.Context, endpoint string, req, resp any) error {
	body := []byte("{}")
	if req != nil {
		var err error
		if body, err = json.Marshal(req); err != nil {
			return err
		}
	}

	return c.retry(ctx, endpoint, isRetryable, func() (time.Duration, error) {
		httpReq, err := c.newRequest(ctx, endpoint, bytes.NewReader(body))
		if err != nil {
			return 0, err
		}
		httpReq.Header.Set("Content-Type", "application/json")
		return c.send(httpReq, endpoint, resp)
	})
}

func (c *Client) retry(ctx context.Context, endpoint string, retryable func(error) bool, attemptFn func() (time.Duration, error)) error {
	for attempt := 1; ; attempt++ {
		retryAfter, err := attemptFn()
		if err == nil || !retryable(err) || attempt >= c.maxAttempts {
			return err
		}
		if isRateLimited(err) && retryAfter > c.maxRateLimitWait {
			c.logf("%s: レート制限のため失敗させます (解除まで %v)", endpoint, retryAfter)
			return err
		}
		wait := retryAfter
		if wait == 0 {
			wait = c.retryBase << (attempt - 1)
		}
		if wait > c.slowWait {
			c.logf("%s: %sのため %v 待ちます", endpoint, retryReason(err), wait)
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func isRetryable(err error) bool {
	return isRateLimited(err) || statusOf(err) >= 500
}

func isRateLimited(err error) bool {
	return statusOf(err) == http.StatusTooManyRequests
}

func statusOf(err error) int {
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		return 0
	}
	return apiErr.Status
}

func retryReason(err error) string {
	if isRateLimited(err) {
		return "レート制限"
	}
	return "サーバーエラー"
}

func (c *Client) newRequest(ctx context.Context, endpoint string, body io.Reader) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/api/"+endpoint, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	return req, nil
}

func (c *Client) send(httpReq *http.Request, endpoint string, resp any) (time.Duration, error) {
	return c.roundTrip(httpReq, func(body io.Reader) error {
		if resp == nil {
			_, _ = io.Copy(io.Discard, body)
			return nil
		}
		if err := json.NewDecoder(body).Decode(resp); err != nil {
			return fmt.Errorf("misskey: decode %s response: %w", endpoint, err)
		}
		return nil
	})
}

func (c *Client) roundTrip(httpReq *http.Request, onSuccess func(io.Reader) error) (time.Duration, error) {
	httpResp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return 0, err
	}
	defer httpResp.Body.Close()

	if httpResp.StatusCode >= 400 {
		apiErr := &APIError{Status: httpResp.StatusCode}
		var payload struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if data, _ := io.ReadAll(httpResp.Body); json.Unmarshal(data, &payload) == nil {
			apiErr.Code = payload.Error.Code
			apiErr.Message = payload.Error.Message
		}
		return parseRetryAfter(httpResp.Header.Get("Retry-After")), apiErr
	}

	if httpResp.StatusCode == http.StatusNoContent {
		_, _ = io.Copy(io.Discard, httpResp.Body)
		return 0, nil
	}
	return 0, onSuccess(httpResp.Body)
}

// 秒数形式だけを解釈する。HTTP 日付形式は無視して指数バックオフに任せる。
func parseRetryAfter(v string) time.Duration {
	secs, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || secs < 0 {
		return 0
	}
	return time.Duration(secs) * time.Second
}
