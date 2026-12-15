# MiDrive

Misskey のドライブを Linux の FUSE ファイルシステムとしてマウントする CLI です。ファイルマネージャーで画像の整理やまとめてのアップロードができます。

## インストール

FUSE3 (`/dev/fuse` と `fusermount3`) と Go が必要です。

```sh
go build -o ~/.local/bin/midrive ./cmd/midrive
```

## ログイン

ブラウザで認証する方法 (MiAuth):

```sh
midrive login                      # 既定は misskey.io
midrive login --host example.com   # ほかのサーバー
```

`xdg-open` でブラウザを開きます。開けない場合は URL が表示されるので、手動で開いてください。

アクセストークンを直接渡す方法。トークンには `read:drive`、`write:drive`、`read:account` の権限が必要です。

```sh
midrive login --token
```

端末ではトークンの入力は表示されません。パイプで渡すこともできます。設定は `~/.config/midrive/config.toml` (権限 0600) に保存されます。

## マウント

```sh
mkdir -p ~/Misskey
midrive mount ~/Misskey
```

`Ctrl+C` (SIGINT) か SIGTERM で、アンマウントして終了します。別の端末からは次のようにアンマウントできます。

```sh
fusermount3 -u ~/Misskey
```

オプション:

- `--cache-size 2GiB` : ファイル中身のキャッシュの上限 (`500MiB` やバイト数も可)。キャッシュは `~/.cache/midrive/<ホスト>/` に置かれます
- `--list-ttl 30s` : 一覧を取り直すまでの時間

## 起動時の自動マウント

```sh
mkdir -p ~/.config/systemd/user
cp contrib/systemd/midrive.service ~/.config/systemd/user/
systemctl --user daemon-reload
systemctl --user enable --now midrive.service
```

先に `midrive login` を済ませ、`~/.local/bin/midrive` にインストールしておいてください。マウント先の `~/Misskey` はユニットが作ります。停止時はプログラム自身がアンマウントします (使用中で外せないときは遅延アンマウントします)。失敗したときは 10 秒後に再起動しますが、未ログインのときは再起動しません。

## 動作のルール

- 既存ファイルの中身は上書きできません。差し替えるには、削除して新しく作ってください
- ノートやチャットに添付されているファイル、現在のアイコンやバナーに使われているファイルは削除できません
- ゴミ箱はありません。ファイルマネージャーの「ゴミ箱へ移動」は、完全に削除してよいかの確認になります。削除すると元に戻せません
- 名前が `.` で始まるファイルやフォルダは作れません
- 同じフォルダに同じ名前のファイルがあるときは `name (2).ext` のように表示します
- 名前に含まれる `/` は `／` (全角) で表示します
- 同じ画像でも別のファイルとしてアップロードされます
- Web など別の場所での変更が反映されるまで、最大で約 30 秒かかります。削除する前に、一覧を開き直して最新の状態を確認してください
