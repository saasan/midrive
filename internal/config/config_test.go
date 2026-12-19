package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSaveWritesFileWith0600AndDir0700(t *testing.T) {
	path := filepath.Join(t.TempDir(), "midrive", "config.toml")
	if err := Save(path, Config{Host: "misskey.io", Token: "secret"}); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("file mode = %v, want 0600", fi.Mode().Perm())
	}
	di, err := os.Stat(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if di.Mode().Perm() != 0o700 {
		t.Errorf("dir mode = %v, want 0700", di.Mode().Perm())
	}
}

func TestSaveTightensPermissionsOfExistingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Save(path, Config{Host: "h", Token: "t"}); err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Stat(path)
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("file mode = %v, want 0600", fi.Mode().Perm())
	}
}

func TestLoadRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	want := Config{Host: "example.com", Token: "tok"}
	if err := Save(path, want); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestLoadMissingFileReturnsDefaultHostWithoutToken(t *testing.T) {
	got, err := Load(filepath.Join(t.TempDir(), "none.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if got.Host != "misskey.io" || got.Token != "" {
		t.Errorf("got %+v", got)
	}
}

func TestDefaultPathUsesXDGConfigHome(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "/xdg")
	got, err := DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	if got != "/xdg/midrive/config.toml" {
		t.Errorf("got %q", got)
	}
}

func TestDefaultPathFallsBackToHomeDotConfig(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", "/home/u")
	got, err := DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	if got != "/home/u/.config/midrive/config.toml" {
		t.Errorf("got %q", got)
	}
}

func TestSaveReplacesWorldReadableConfigWith0600FileAndLeavesNoTempFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte("host = \"old\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Save(path, Config{Host: "h", Token: "secret"}); err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Stat(path)
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("file mode = %v, want 0600", fi.Mode().Perm())
	}
	got, err := Load(path)
	if err != nil || got.Token != "secret" {
		t.Errorf("got %+v, err %v", got, err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Errorf("unexpected files in dir: %v", entries)
	}
}

func TestSaveTightensExistingConfigDirButNotItsParent(t *testing.T) {
	parent := t.TempDir()
	if err := os.Chmod(parent, 0o755); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(parent, "midrive")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := Save(filepath.Join(dir, "config.toml"), Config{Host: "h"}); err != nil {
		t.Fatal(err)
	}
	di, _ := os.Stat(dir)
	if di.Mode().Perm() != 0o700 {
		t.Errorf("dir mode = %v, want 0700", di.Mode().Perm())
	}
	pi, _ := os.Stat(parent)
	if pi.Mode().Perm() != 0o755 {
		t.Errorf("parent mode = %v, want unchanged 0755", pi.Mode().Perm())
	}
}

func TestSaveSucceedsDespiteStaleTempFileFromCrashedSave(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".config.toml.tmp"), []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config.toml")
	if err := Save(path, Config{Host: "h", Token: "t"}); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil || got.Token != "t" {
		t.Errorf("got %+v, err %v", got, err)
	}
}

func TestRemoveDeletesConfigAndReportsWhetherItExisted(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := Save(path, Config{Host: "example.com", Token: "tok"}); err != nil {
		t.Fatal(err)
	}
	existed, err := Remove(path)
	if err != nil || !existed {
		t.Fatalf("first Remove = (%v, %v), want (true, nil)", existed, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("config still exists after Remove (stat err = %v)", err)
	}
	existed, err = Remove(path)
	if err != nil || existed {
		t.Errorf("second Remove = (%v, %v), want (false, nil)", existed, err)
	}
}
