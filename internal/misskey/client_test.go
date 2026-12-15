package misskey

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestCallSendsBearerTokenAndJSONBody(t *testing.T) {
	var gotAuth, gotType, gotPath string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotType = r.Header.Get("Content-Type")
		gotPath = r.URL.Path
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		json.NewDecoder(r.Body).Decode(&gotBody)
		w.Write([]byte(`{"id":"abc"}`))
	}))
	defer srv.Close()

	var resp struct{ ID string }
	c := New(srv.URL, "tok")
	if err := c.Call(context.Background(), "drive/files", map[string]any{"limit": 10}, &resp); err != nil {
		t.Fatal(err)
	}
	if gotAuth != "Bearer tok" {
		t.Errorf("Authorization = %q", gotAuth)
	}
	if gotType != "application/json" {
		t.Errorf("Content-Type = %q", gotType)
	}
	if gotPath != "/api/drive/files" {
		t.Errorf("path = %q", gotPath)
	}
	if gotBody["limit"] != float64(10) {
		t.Errorf("body = %v", gotBody)
	}
	if resp.ID != "abc" {
		t.Errorf("resp = %+v", resp)
	}
}

func TestCallDecodesMisskeyErrorIntoAPIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		w.Write([]byte(`{"error":{"code":"NO_SUCH_FILE","message":"x"}}`))
	}))
	defer srv.Close()

	err := New(srv.URL, "t").Call(context.Background(), "drive/files/show", nil, nil)
	if !IsCode(err, "NO_SUCH_FILE") {
		t.Fatalf("IsCode false for %v", err)
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != 400 || apiErr.Message != "x" {
		t.Errorf("err = %#v", err)
	}
}

func TestCallRetriesRateLimitThenSucceeds(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) <= 2 {
			w.WriteHeader(429)
			return
		}
		w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	c := New(srv.URL, "t", WithRetry(5, time.Millisecond))
	if err := c.Call(context.Background(), "x", nil, &struct{}{}); err != nil {
		t.Fatal(err)
	}
	if n.Load() != 3 {
		t.Errorf("requests = %d, want 3", n.Load())
	}
}

func TestCallGivesUpAfterMaxAttempts(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		w.WriteHeader(503)
	}))
	defer srv.Close()

	err := New(srv.URL, "t", WithRetry(5, time.Millisecond)).Call(context.Background(), "x", nil, nil)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != 503 {
		t.Fatalf("err = %#v", err)
	}
	if n.Load() != 5 {
		t.Errorf("requests = %d, want 5", n.Load())
	}
}

func TestCallDoesNotRetryClientErrors(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		w.WriteHeader(400)
	}))
	defer srv.Close()

	err := New(srv.URL, "t", WithRetry(5, time.Millisecond)).Call(context.Background(), "x", nil, nil)
	if err == nil {
		t.Fatal("expected error")
	}
	if n.Load() != 1 {
		t.Errorf("requests = %d, want 1", n.Load())
	}
}

func TestCallAcceptsNoContent(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(204)
	}))
	defer srv.Close()

	if err := New(srv.URL, "t").Call(context.Background(), "x", nil, nil); err != nil {
		t.Fatal(err)
	}
}

func TestCallFollowsRetryAfterSeconds(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(429)
			return
		}
		w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	start := time.Now()
	c := New(srv.URL, "t", WithRetry(3, time.Millisecond))
	if err := c.Call(context.Background(), "x", nil, &struct{}{}); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d < 900*time.Millisecond {
		t.Errorf("waited %v, want about 1s", d)
	}
}

func TestCallStopsWaitingWhenContextCanceled(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(503)
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := New(srv.URL, "t", WithRetry(5, time.Hour)).Call(ctx, "x", nil, nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Error("did not stop promptly")
	}
}

func TestNewUsesHTTPSForBareHost(t *testing.T) {
	c := New("misskey.io", "t")
	if c.Host() != "misskey.io" {
		t.Errorf("Host = %q", c.Host())
	}
	if c.baseURL != "https://misskey.io" {
		t.Errorf("baseURL = %q", c.baseURL)
	}
}

func TestDefaultClientBoundsConnectAndResponseHeaderWaitsWithoutWholeRequestTimeout(t *testing.T) {
	h := New("example.invalid", "tok").httpClient
	if h.Timeout != 0 {
		t.Errorf("Timeout = %v, want none (large transfers)", h.Timeout)
	}
	tr, ok := h.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("Transport = %T, want *http.Transport", h.Transport)
	}
	if tr == http.DefaultTransport {
		t.Error("Transport must be a clone, not the shared DefaultTransport")
	}
	if tr.TLSHandshakeTimeout != 10*time.Second {
		t.Errorf("TLSHandshakeTimeout = %v, want 10s", tr.TLSHandshakeTimeout)
	}
	if tr.ResponseHeaderTimeout != 120*time.Second {
		t.Errorf("ResponseHeaderTimeout = %v, want 120s", tr.ResponseHeaderTimeout)
	}
	if tr.DialContext == nil {
		t.Error("DialContext must be set with a connect timeout")
	}
}
