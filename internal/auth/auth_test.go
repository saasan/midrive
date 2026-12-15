package auth

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"testing"
	"time"

	"midrive/internal/misskey"
	"midrive/internal/misskey/fakemisskey"
)

func TestMiAuthURLHasExactPermissions(t *testing.T) {
	raw := MiAuthURL("https://misskey.io", "sess", "http://127.0.0.1:1234/callback")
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
	if q.Get("callback") != "http://127.0.0.1:1234/callback" {
		t.Errorf("callback = %q", q.Get("callback"))
	}
}

func TestLoginMiAuthReturnsTokenAfterCallback(t *testing.T) {
	fake := fakemisskey.New(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	open := func(raw string) error {
		u, err := url.Parse(raw)
		if err != nil {
			return err
		}
		fake.ApproveMiAuth(path.Base(u.Path), "tok")
		resp, err := http.Get(u.Query().Get("callback"))
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}
	token, err := LoginMiAuth(ctx, fake.URL(), open)
	if err != nil {
		t.Fatal(err)
	}
	if token != "tok" {
		t.Errorf("token = %q", token)
	}
}

func TestLoginMiAuthFailsWhenUserDeniedAccess(t *testing.T) {
	fake := fakemisskey.New(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	open := func(raw string) error {
		u, _ := url.Parse(raw)
		resp, err := http.Get(u.Query().Get("callback"))
		if err != nil {
			return err
		}
		resp.Body.Close()
		return nil
	}
	if _, err := LoginMiAuth(ctx, fake.URL(), open); err == nil {
		t.Fatal("expected error when session was not approved")
	}
}

func TestLoginMiAuthStopsWaitingWhenContextCancelled(t *testing.T) {
	fake := fakemisskey.New(t)
	ctx, cancel := context.WithCancel(context.Background())
	open := func(string) error { cancel(); return nil }
	if _, err := LoginMiAuth(ctx, fake.URL(), open); err == nil {
		t.Fatal("expected error")
	}
}

func TestLoginMiAuthKeepsWaitingWhenOpenFails(t *testing.T) {
	fake := fakemisskey.New(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var gotURL string
	open := func(raw string) error {
		gotURL = raw
		go func() {
			u, _ := url.Parse(raw)
			fake.ApproveMiAuth(path.Base(u.Path), "tok2")
			resp, err := http.Get(u.Query().Get("callback"))
			if err == nil {
				resp.Body.Close()
			}
		}()
		return io.ErrClosedPipe
	}
	token, err := LoginMiAuth(ctx, fake.URL(), open)
	if err != nil {
		t.Fatal(err)
	}
	if token != "tok2" || !strings.Contains(gotURL, "/miauth/") {
		t.Errorf("token=%q url=%q", token, gotURL)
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
