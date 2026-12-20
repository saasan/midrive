package auth

import (
	"context"
	"io"
	"net/url"
	"path"
	"strings"
	"testing"
	"time"

	"github.com/saasan/midrive/internal/misskey"
	"github.com/saasan/midrive/internal/misskey/fakemisskey"
)

func TestMiAuthURLHasExactPermissionsAndNoCallback(t *testing.T) {
	raw := MiAuthURL("https://misskey.io", "sess")
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if u.Path != "/miauth/sess" {
		t.Errorf("path = %q", u.Path)
	}
	q := u.Query()
	if q.Get("permission") != "read:drive,write:drive,read:account" {
		t.Errorf("permission = %q", q.Get("permission"))
	}
	if q.Get("name") != "MiDrive" {
		t.Errorf("name = %q", q.Get("name"))
	}
	if q.Has("callback") {
		t.Errorf("callback must not be set: %q", q.Get("callback"))
	}
}

func fastPolling(t *testing.T, timeout time.Duration) {
	t.Helper()
	oldInterval, oldTimeout := pollInterval, approvalTimeout
	pollInterval, approvalTimeout = 10*time.Millisecond, timeout
	t.Cleanup(func() { pollInterval, approvalTimeout = oldInterval, oldTimeout })
}

func approveLater(fake *fakemisskey.Server, raw, token string) {
	go func() {
		time.Sleep(50 * time.Millisecond)
		u, _ := url.Parse(raw)
		fake.ApproveMiAuth(path.Base(u.Path), token)
	}()
}

func TestLoginMiAuthReturnsTokenOnceUserApproves(t *testing.T) {
	fastPolling(t, 10*time.Second)
	fake := fakemisskey.New(t)
	open := func(raw string) error { approveLater(fake, raw, "tok"); return nil }

	token, err := LoginMiAuth(context.Background(), fake.URL(), open, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if token != "tok" {
		t.Errorf("token = %q", token)
	}
}

func TestLoginMiAuthShowsURLEvenWhenBrowserOpens(t *testing.T) {
	fastPolling(t, 10*time.Second)
	fake := fakemisskey.New(t)
	var opened string
	open := func(raw string) error { opened = raw; approveLater(fake, raw, "tok"); return nil }

	var out strings.Builder
	if _, err := LoginMiAuth(context.Background(), fake.URL(), open, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), opened) {
		t.Errorf("output %q does not contain URL %q", out.String(), opened)
	}
}

func TestLoginMiAuthKeepsWaitingWhenBrowserFailsToOpen(t *testing.T) {
	fastPolling(t, 10*time.Second)
	fake := fakemisskey.New(t)
	open := func(raw string) error { approveLater(fake, raw, "tok2"); return io.ErrClosedPipe }

	token, err := LoginMiAuth(context.Background(), fake.URL(), open, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if token != "tok2" {
		t.Errorf("token = %q", token)
	}
}

func TestLoginMiAuthGivesUpWhenNotApprovedInTime(t *testing.T) {
	fastPolling(t, 100*time.Millisecond)
	fake := fakemisskey.New(t)
	open := func(string) error { return nil }

	if _, err := LoginMiAuth(context.Background(), fake.URL(), open, io.Discard); err == nil {
		t.Fatal("expected error when session was never approved")
	}
}

func TestLoginMiAuthStopsWaitingWhenContextCancelled(t *testing.T) {
	fastPolling(t, 10*time.Second)
	fake := fakemisskey.New(t)
	ctx, cancel := context.WithCancel(context.Background())
	open := func(string) error { cancel(); return nil }
	if _, err := LoginMiAuth(ctx, fake.URL(), open, io.Discard); err == nil {
		t.Fatal("expected error")
	}
}

func TestVerifyTokenReturnsUserForValidToken(t *testing.T) {
	fake := fakemisskey.New(t)
	u, err := VerifyToken(context.Background(), misskey.New(fake.URL(), fake.Token))
	if err != nil {
		t.Fatal(err)
	}
	if u.Username != "tester" {
		t.Errorf("username = %q", u.Username)
	}
}

func TestVerifyTokenRejectsInvalidToken(t *testing.T) {
	fake := fakemisskey.New(t)
	if _, err := VerifyToken(context.Background(), misskey.New(fake.URL(), "wrong")); err == nil {
		t.Fatal("expected error")
	}
}
