package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"runtime/debug"

	"github.com/saasan/midrive/internal/config"
)

type command struct {
	name    string
	summary string
	usage   string
}

var commands = []command{
	{
		name:    "login",
		summary: "Misskey にログインする",
		usage: `使い方: midrive login [--token] [--host HOST]

Misskey にログインし、トークンを ~/.config/midrive/config.toml に保存する。
--token を付けなければ、ブラウザで認証 (MiAuth) する。

オプション:
  --host HOST   Misskey のホスト名または URL (既定値: ` + config.DefaultHost + `)
  --token       ブラウザを使わず、アクセストークンを標準入力から読む
                (read:drive、write:drive、read:account の権限が必要)
`,
	},
	{
		name:    "logout",
		summary: "保存したトークンを削除する",
		usage: `使い方: midrive logout

~/.config/midrive/config.toml を削除する。マウント中の midrive mount は動き続ける。
サーバー側のトークンは有効なまま残るため、不要であれば Misskey の設定画面から取り消すこと。
`,
	},
	{
		name:    "status",
		summary: "ログイン先のサーバーとユーザーを表示する",
		usage: `使い方: midrive status

保存したトークンでサーバーに問い合わせ、ログイン先のホストとユーザーを表示する。
ログインしていなければ終了コード 3 で終了する。
`,
	},
	{
		name:    "mount",
		summary: "ドライブをマウントする",
		usage: `使い方: midrive mount [--cache-size SIZE] [--list-ttl DURATION] <dir>

ドライブを <dir> にマウントする。Ctrl+C か SIGTERM を受けると、アンマウントして終了する。
オプションは <dir> より前に書く。

オプション:
  --cache-size SIZE     ファイル中身のキャッシュの上限 (既定値: ` + defaultCacheSize + `。500MiB やバイト数も可)
  --list-ttl DURATION   一覧を取り直すまでの時間 (既定値: ` + defaultListTTL.String() + `)
`,
	},
	{
		name:    "version",
		summary: "バージョンを表示する",
		usage: `使い方: midrive version

バージョンを表示する。midrive --version でも表示できる。
`,
	},
	{
		name:    "help",
		summary: "ヘルプを表示する",
		usage: `使い方: midrive help [<コマンド>]

<コマンド> の使い方を表示する。<コマンド> を省くと、コマンドの一覧を表示する。
`,
	},
}

func findCommand(name string) (command, bool) {
	for _, c := range commands {
		if c.name == name {
			return c, true
		}
	}
	return command{}, false
}

func writeOverview(w io.Writer) {
	fmt.Fprint(w, "midrive - Misskey のドライブを FUSE でマウントする\n\n使い方:\n  midrive <コマンド> [オプション]\n\nコマンド:\n")
	for _, c := range commands {
		fmt.Fprintf(w, "  %-8s %s\n", c.name, c.summary)
	}
	fmt.Fprint(w, "\n各コマンドの詳細は midrive help <コマンド> で表示する。\n")
}

// writeUsage は cmd が空ならコマンドの一覧を書く。
func writeUsage(w io.Writer, cmd string) {
	if c, ok := findCommand(cmd); ok {
		fmt.Fprint(w, c.usage)
		return
	}
	writeOverview(w)
}

// ヘルプを標準出力に表示済みであることを run に伝える。
var errHelpShown = errors.New("ヘルプを表示した")

type usageError struct {
	cmd string
	msg string
}

func (e usageError) Error() string { return e.msg }

// flag の既定出力は英語なので捨て、使い方は commands の文で出す。
func parseFlags(fl *flag.FlagSet, cmd string, args []string, stdout io.Writer) error {
	fl.SetOutput(io.Discard)
	err := fl.Parse(args)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, flag.ErrHelp):
		writeUsage(stdout, cmd)
		return errHelpShown
	default:
		return usageError{cmd: cmd, msg: "オプションが正しくありません: " + err.Error()}
	}
}

func runHelp(args []string, stdout io.Writer) error {
	switch len(args) {
	case 0:
		writeOverview(stdout)
		return nil
	case 1:
		c, ok := findCommand(args[0])
		if !ok {
			return usageError{cmd: "help", msg: "不明なコマンド: " + args[0]}
		}
		fmt.Fprint(stdout, c.usage)
		return nil
	default:
		return usageError{cmd: "help", msg: "コマンドは 1 つだけ指定してください"}
	}
}

// go build はタグ付きのクリーンなコミットなら v1.0.0、それ以外は疑似バージョンを
// Main.Version に埋め込む。-ldflags -X で上書きする必要はない。
func versionString(info *debug.BuildInfo, ok bool) string {
	if !ok || info == nil || info.Main.Version == "" {
		return "midrive (devel)"
	}
	return "midrive " + info.Main.Version
}

func runVersion(args []string, stdout io.Writer) error {
	if len(args) != 0 {
		return usageError{cmd: "version", msg: "version に引数は指定できません"}
	}
	fmt.Fprintln(stdout, versionString(debug.ReadBuildInfo()))
	return nil
}
