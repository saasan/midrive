package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/saasan/midrive/internal/config"
	"github.com/saasan/midrive/internal/misskey/fakemisskey"
)

func runCmd(t *testing.T, stdin string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = run(args, strings.NewReader(stdin), &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestMountWithoutLoginFails(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	code, _, stderr := runCmd(t, "", "mount", t.TempDir())
	if code != 3 {
		t.Errorf("exit code = %d, want 3 (not restarted by systemd)", code)
	}
	if !strings.Contains(stderr, "midrive login") {
		t.Errorf("stderr = %q, want a hint to run midrive login", stderr)
	}
}

func TestLoginTokenSavesVerifiedToken(t *testing.T) {
	cfgHome := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgHome)
	fake := fakemisskey.New(t)

	code, stdout, stderr := runCmd(t, "  test-token\n", "login", "--token", "--host", fake.URL())
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	if !strings.Contains(stdout, "ログインしました: @") {
		t.Errorf("stdout = %q, want login confirmation", stdout)
	}
	got, err := config.Load(filepath.Join(cfgHome, "midrive", "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if got.Token != "test-token" || got.Host != fake.URL() {
		t.Errorf("saved config = %+v", got)
	}
}

func TestLoginTokenRejectsBadToken(t *testing.T) {
	cfgHome := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgHome)
	fake := fakemisskey.New(t)

	code, _, stderr := runCmd(t, "wrong-token\n", "login", "--token", "--host", fake.URL())
	if code != 1 {
		t.Errorf("exit code = %d, want 1", code)
	}
	if stderr == "" {
		t.Error("stderr is empty, want an error message")
	}
	if _, err := os.Stat(filepath.Join(cfgHome, "midrive", "config.toml")); !os.IsNotExist(err) {
		t.Errorf("config.toml exists after a rejected token (stat err = %v)", err)
	}
}

func TestParseSizeAcceptsBinaryUnitsAndPlainBytes(t *testing.T) {
	for in, want := range map[string]int64{
		"2GiB": 2 << 30, "500MiB": 500 << 20, "64KiB": 64 << 10, "1024": 1024, "1TiB": 1 << 40,
	} {
		got, err := parseSize(in)
		if err != nil || got != want {
			t.Errorf("parseSize(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"", "abc", "-1GiB", "0", "2GB", "9223372036854775807GiB"} {
		if _, err := parseSize(in); err == nil {
			t.Errorf("parseSize(%q) succeeded, want error", in)
		}
	}
}

func TestRemoveStaleUploadsDeletesOnlyUploadTempFiles(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"upload-123", "upload-abc", "other"} {
		if err := os.WriteFile(filepath.Join(dir, n), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := removeStaleUploads(dir); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 || entries[0].Name() != "other" {
		t.Errorf("remaining = %v, want only \"other\"", entries)
	}
	if err := removeStaleUploads(filepath.Join(dir, "missing")); err != nil {
		t.Errorf("missing dir: %v", err)
	}
}

func TestMountRejectsNonPositiveListTTLAndCacheSize(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	for _, args := range [][]string{
		{"--list-ttl", "0s"},
		{"--list-ttl", "-1s"},
		{"--cache-size", "0"},
		{"--cache-size", "-1"},
	} {
		code, _, stderr := runCmd(t, "", append(append([]string{"mount"}, args...), t.TempDir())...)
		if code != 1 {
			t.Errorf("%v: exit code = %d, want 1", args, code)
		}
		if stderr == "" {
			t.Errorf("%v: stderr is empty, want an error message", args)
		}
	}
}
