package main

import (
	"runtime/debug"
	"strings"
	"testing"
)

func TestExplicitHelpPrintsOverviewToStdout(t *testing.T) {
	for _, arg := range []string{"-h", "--help", "help"} {
		code, stdout, stderr := runCmd(t, "", arg)
		if code != 0 {
			t.Errorf("%s: exit code = %d, want 0", arg, code)
		}
		if stderr != "" {
			t.Errorf("%s: stderr = %q, want empty", arg, stderr)
		}
		for _, want := range []string{"使い方:", "コマンド:", "login", "mount"} {
			if !strings.Contains(stdout, want) {
				t.Errorf("%s: stdout = %q, want %q", arg, stdout, want)
			}
		}
	}
}

func TestNoArgsPrintsOverviewToStderrAsUsageError(t *testing.T) {
	code, stdout, stderr := runCmd(t, "")
	if code != 2 {
		t.Errorf("exit code = %d, want 2", code)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	if !strings.Contains(stderr, "コマンド:") {
		t.Errorf("stderr = %q, want the command list", stderr)
	}
}

func TestUnknownCommandIsUsageError(t *testing.T) {
	code, stdout, stderr := runCmd(t, "", "nosuch")
	if code != 2 {
		t.Errorf("exit code = %d, want 2", code)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	for _, want := range []string{"nosuch", "使い方:"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr = %q, want %q", stderr, want)
		}
	}
}

func TestSubcommandHelpPrintsJapaneseUsageToStdout(t *testing.T) {
	for _, tc := range []struct {
		args    []string
		cmd     string
		options []string
	}{
		{[]string{"help", "login"}, "login", []string{"--token", "--host"}},
		{[]string{"login", "-h"}, "login", nil},
		{[]string{"login", "--help"}, "login", nil},
		{[]string{"help", "mount"}, "mount", []string{"--cache-size", "--list-ttl"}},
		{[]string{"mount", "-h"}, "mount", nil},
	} {
		code, stdout, stderr := runCmd(t, "", tc.args...)
		if code != 0 {
			t.Errorf("%v: exit code = %d, want 0", tc.args, code)
		}
		if stderr != "" {
			t.Errorf("%v: stderr = %q, want empty", tc.args, stderr)
		}
		if !strings.Contains(stdout, "使い方: midrive "+tc.cmd) {
			t.Errorf("%v: stdout = %q, want Japanese usage of %s", tc.args, stdout, tc.cmd)
		}
		if strings.Contains(stdout, "Usage of") {
			t.Errorf("%v: stdout = %q, contains the flag package's English usage", tc.args, stdout)
		}
		for _, opt := range tc.options {
			if !strings.Contains(stdout, opt) {
				t.Errorf("%v: stdout = %q, want option %s", tc.args, stdout, opt)
			}
		}
	}
}

func TestHelpForUnknownOrExtraCommandsIsUsageError(t *testing.T) {
	for _, args := range [][]string{{"help", "nosuch"}, {"help", "login", "mount"}} {
		code, stdout, stderr := runCmd(t, "", args...)
		if code != 2 {
			t.Errorf("%v: exit code = %d, want 2", args, code)
		}
		if stdout != "" {
			t.Errorf("%v: stdout = %q, want empty", args, stdout)
		}
		if stderr == "" {
			t.Errorf("%v: stderr is empty, want an error message", args)
		}
	}
}

func TestBadFlagsAndArgumentsAreUsageErrors(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := t.TempDir()
	for _, args := range [][]string{
		{"login", "--nope"},
		{"mount", "--version", dir},
		{"mount"},
		{"mount", dir, "--list-ttl", "10s"},
	} {
		code, stdout, stderr := runCmd(t, "", args...)
		if code != 2 {
			t.Errorf("%v: exit code = %d, want 2", args, code)
		}
		if stdout != "" {
			t.Errorf("%v: stdout = %q, want empty", args, stdout)
		}
		if !strings.Contains(stderr, "使い方: midrive ") {
			t.Errorf("%v: stderr = %q, want Japanese usage", args, stderr)
		}
		if strings.Contains(stderr, "Usage of") {
			t.Errorf("%v: stderr = %q, contains the flag package's English usage", args, stderr)
		}
	}
}

func TestVersionStringUsesMainModuleVersion(t *testing.T) {
	for _, tc := range []struct {
		info *debug.BuildInfo
		ok   bool
		want string
	}{
		{&debug.BuildInfo{Main: debug.Module{Version: "v1.0.0"}}, true, "midrive v1.0.0"},
		{
			&debug.BuildInfo{Main: debug.Module{Version: "v1.0.1-0.20261220093000-4362729abcde+dirty"}}, true,
			"midrive v1.0.1-0.20261220093000-4362729abcde+dirty",
		},
		{&debug.BuildInfo{}, true, "midrive (devel)"},
		{nil, false, "midrive (devel)"},
	} {
		if got := versionString(tc.info, tc.ok); got != tc.want {
			t.Errorf("versionString(%+v, %v) = %q, want %q", tc.info, tc.ok, got, tc.want)
		}
	}
}

func TestVersionCommandAndFlagPrintVersionToStdout(t *testing.T) {
	for _, arg := range []string{"--version", "version"} {
		code, stdout, stderr := runCmd(t, "", arg)
		if code != 0 {
			t.Errorf("%s: exit code = %d, want 0", arg, code)
		}
		if stderr != "" {
			t.Errorf("%s: stderr = %q, want empty", arg, stderr)
		}
		if !strings.HasPrefix(stdout, "midrive ") || !strings.HasSuffix(stdout, "\n") || strings.Count(stdout, "\n") != 1 {
			t.Errorf("%s: stdout = %q, want one line starting with \"midrive \"", arg, stdout)
		}
	}
	if _, stdout, _ := runCmd(t, "", "help"); !strings.Contains(stdout, "version") {
		t.Errorf("help stdout = %q, want version listed", stdout)
	}
	if code, _, _ := runCmd(t, "", "help", "version"); code != 0 {
		t.Errorf("help version: exit code = %d, want 0", code)
	}
	if code, _, _ := runCmd(t, "", "version", "extra"); code != 2 {
		t.Errorf("version extra: exit code = %d, want 2", code)
	}
}
