package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/saasan/midrive/internal/config"
	"github.com/saasan/midrive/internal/misskey/fakemisskey"
)

// loginForTest はトークンでログインし、設定ファイルのパスを返す。
func loginForTest(t *testing.T, fake *fakemisskey.Server) string {
	t.Helper()
	cfgHome := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgHome)
	if code, _, stderr := runCmd(t, "test-token\n", "login", "--token", "--host", fake.URL()); code != 0 {
		t.Fatalf("login: exit code = %d, stderr = %q", code, stderr)
	}
	return filepath.Join(cfgHome, "midrive", "config.toml")
}

func TestLogoutDeletesSavedConfig(t *testing.T) {
	path := loginForTest(t, fakemisskey.New(t))

	code, stdout, stderr := runCmd(t, "", "logout")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	for _, want := range []string{"ログアウトしました", "取り消"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout = %q, want %q", stdout, want)
		}
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("config.toml exists after logout (stat err = %v)", err)
	}
	if code, _, _ := runCmd(t, "", "mount", t.TempDir()); code != 3 {
		t.Errorf("mount after logout: exit code = %d, want 3", code)
	}
}

func TestLogoutWithHostOnlyConfigDeletesIt(t *testing.T) {
	cfgHome := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgHome)
	path := filepath.Join(cfgHome, "midrive", "config.toml")
	if err := config.Save(path, config.Config{Host: "example.com"}); err != nil {
		t.Fatal(err)
	}

	code, stdout, _ := runCmd(t, "", "logout")
	if code != 0 {
		t.Errorf("exit code = %d, want 0", code)
	}
	if !strings.Contains(stdout, "ログアウトしました") {
		t.Errorf("stdout = %q, want logout confirmation", stdout)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("config.toml exists after logout (stat err = %v)", err)
	}
}

func TestLogoutWithoutLoginSucceeds(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	code, stdout, _ := runCmd(t, "", "logout")
	if code != 0 {
		t.Errorf("exit code = %d, want 0", code)
	}
	if !strings.Contains(stdout, "ログインしていません") {
		t.Errorf("stdout = %q, want a not-logged-in notice", stdout)
	}
}

func TestStatusShowsHostAndUser(t *testing.T) {
	fake := fakemisskey.New(t)
	loginForTest(t, fake)

	code, stdout, stderr := runCmd(t, "", "status")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	for _, want := range []string{"ホスト: " + fake.URL() + "\n", "ユーザー: @"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout = %q, want %q", stdout, want)
		}
	}
}

func TestStatusWithoutLoginExitsNotLoggedIn(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	code, _, stderr := runCmd(t, "", "status")
	if code != 3 {
		t.Errorf("exit code = %d, want 3", code)
	}
	if !strings.Contains(stderr, "midrive login") {
		t.Errorf("stderr = %q, want a hint to run midrive login", stderr)
	}
}

func TestStatusWithRevokedTokenIsRuntimeError(t *testing.T) {
	fake := fakemisskey.New(t)
	loginForTest(t, fake)
	fake.Token = "revoked"

	code, _, stderr := runCmd(t, "", "status")
	if code != 1 {
		t.Errorf("exit code = %d, want 1", code)
	}
	if stderr == "" {
		t.Error("stderr is empty, want an error message")
	}
}

func TestHelpListsLogoutAndStatus(t *testing.T) {
	_, stdout, _ := runCmd(t, "", "help")
	for _, want := range []string{"logout", "status"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("help stdout = %q, want %q", stdout, want)
		}
	}
	for _, cmd := range []string{"logout", "status"} {
		if code, _, _ := runCmd(t, "", "help", cmd); code != 0 {
			t.Errorf("help %s: exit code = %d, want 0", cmd, code)
		}
		if code, _, _ := runCmd(t, "", cmd, "extra"); code != 2 {
			t.Errorf("%s extra: exit code = %d, want 2", cmd, code)
		}
	}
}
