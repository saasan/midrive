package misskey

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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

func New(host, token string, opts ...Option) *Client {
	base := host
	if !strings.Contains(host, "://") {
		base = "https://" + host
	}
	base = strings.TrimRight(base, "/")
	c := &Client{
		baseURL:     base,
		host:        host,
		token:       token,
		httpClient:  http.DefaultClient,
		maxAttempts: 5,
		retryBase:   time.Second,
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

	for attempt := 1; ; attempt++ {
		retryAfter, err := c.do(ctx, endpoint, body, resp)
		if err == nil || !isRetryable(err) || attempt >= c.maxAttempts {
			return err
		}
		wait := retryAfter
		if wait == 0 {
			wait = c.retryBase << (attempt - 1)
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
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	return apiErr.Status == http.StatusTooManyRequests || apiErr.Status >= 500
}

func (c *Client) do(ctx context.Context, endpoint string, body []byte, resp any) (time.Duration, error) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/api/"+endpoint, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+c.token)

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

	if resp == nil || httpResp.StatusCode == http.StatusNoContent {
		_, _ = io.Copy(io.Discard, httpResp.Body)
		return 0, nil
	}
	if err := json.NewDecoder(httpResp.Body).Decode(resp); err != nil {
		return 0, fmt.Errorf("misskey: decode %s response: %w", endpoint, err)
	}
	return 0, nil
}

// 秒数形式だけを解釈する。HTTP 日付形式は無視して指数バックオフに任せる。
func parseRetryAfter(v string) time.Duration {
	secs, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || secs < 0 {
		return 0
	}
	return time.Duration(secs) * time.Second
}
