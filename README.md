# MiDrive

Misskey のドライブを Linux の FUSE ファイルシステムとしてマウントする CLI。
ファイルマネージャーで画像の整理やまとめてのアップロードが可能。

Misskey プロジェクトとは関係のない非公式のツールである。

## 使用上の注意

- 削除したファイルやフォルダは元に戻せない (「ゴミ箱へ移動」も完全な削除となる)
- 既存ファイルの中身は編集・上書きできない
- Web など別の場所での変更が反映されるまで、最大で 60 秒かかる
- フォルダの作成は 1 時間に 10 回まで

詳しくは [動作のルール](#動作のルール) と [レート制限](#レート制限) を参照。

## 動作環境

- Linux: FUSE3 (`/dev/fuse` と `fusermount3`) が必要
- Misskey: Misskey.io の 2026.7.0-io.4a-0cc67fbe1c で動作を確認済み

## インストール

### Release からダウンロードする

GitHub の Release から `midrive-linux-amd64` (x86_64 用) をダウンロードし、以下を実行する。

```sh
install -m 755 midrive-linux-amd64 ~/.local/bin/midrive
```

### go install でインストールする

Go 1.27.5 以上が必要。以下を実行する。

```sh
go install github.com/saasan/midrive/cmd/midrive@latest
```

### ソースからビルドする

Go 1.27.5 以上が必要。リポジトリの最上位で以下を実行する。

```sh
go build -o ~/.local/bin/midrive ./cmd/midrive
```

※ `~/.local/bin/` はパスが通っているディレクトリ

`midrive --version` でバージョンを確認できる。
`midrive: command not found` と表示される場合は、当該ディレクトリへパスを通すこと。

## ログイン

### ブラウザで認証する (MiAuth)

以下のいずれかを実行する。

```sh
midrive login                      # 既定は misskey.io
midrive login --host example.com   # ほかのサーバー
```

`midrive login` を実行すると、`xdg-open` でブラウザが開かれ、同じ URL がターミナルにも表示される。
ブラウザが開かない場合や、別のブラウザで開きたい場合は、その URL を手動で開く。
ブラウザで MiDrive を許可すると数秒でログインが完了する。10 分以内に許可しない場合は失敗する。

### アクセストークンを直接渡す

以下を実行する。トークンには `read:drive`、`write:drive`、`read:account` の権限が必要。

```sh
midrive login --token
```

端末ではトークンの入力は表示されない。パイプで渡すこともできる。

どちらの方法でも、ホストとアクセストークンは `~/.config/midrive/config.toml` (権限 0600) に保存される。
トークンは暗号化されずそのまま保存される。

## マウント

```sh
mkdir -p ~/Misskey
midrive mount ~/Misskey
```

`Ctrl+C` (SIGINT) か SIGTERM を送ると、アンマウントされて終了する。
別の端末からは次のようにアンマウントできる。

```sh
fusermount3 -u ~/Misskey
```

### オプション

`midrive mount` には次のオプションを指定できる。

- `--cache-size 2GiB` : ファイル中身のキャッシュの上限 (既定値は `2GiB`。`500MiB` やバイト数も可)。
  キャッシュは `~/.cache/midrive/<ホスト>/` に保存される
- `--list-ttl 30s` : 一覧を取り直すまでの時間 (既定値は `30s`)

## 起動時の自動マウント

先に MiDrive を `~/.local/bin/midrive` にインストールし、`midrive login` を済ませておく。
そのうえで、同梱の systemd ユーザーユニットを有効にする。

```sh
mkdir -p ~/.config/systemd/user
cp contrib/systemd/midrive.service ~/.config/systemd/user/
systemctl --user daemon-reload
systemctl --user enable --now midrive.service
```

マウント先の `~/Misskey` はユニットの起動時に作成される。前回の異常終了で切れたマウントが残っている場合は、起動前に外される。
停止時はアンマウントされる (使用中で外せない場合は遅延アンマウントされる)。
失敗した場合は 10 秒後に再起動されるが、未ログインの場合は再起動されない。

### ログイン状態の確認とログアウト

`midrive status` を実行すると、保存したトークンでサーバーに問い合わせ、ログイン先のホストとユーザーが表示される。

```
ホスト: misskey.io
ユーザー: @example
```

`midrive logout` を実行すると、設定ファイルが削除される。ただし、マウント中の `midrive mount` は動き続ける。
サーバー側のトークンは有効なまま残るため、不要であれば Misskey の設定画面から取り消すこと。

## 終了コード

| コード | 意味 |
|---|---|
| 0 | 成功、またはヘルプ・バージョンの表示 |
| 1 | 実行時のエラー |
| 2 | 使い方の誤り |
| 3 | 未ログイン |

## 動作のルール

- 既存ファイルの中身は上書きできない
  - 差し替えるには削除して新しく作成する
- ノートやチャットに添付されているファイル、現在のアイコンやバナーに使われているファイルは削除できない
- ゴミ箱はない
  - ファイルマネージャーの「ゴミ箱へ移動」は完全に削除してよいかの確認になる
  - 削除すると元に戻せない
- 名前が `.` で始まるファイルやフォルダは作成できない (元からその名前のものは、名前を変えずに移動できる)
- 名前に `..` や `\` を含むファイル、200 文字を超える名前のファイルはサーバーが受け付けない
  - コピーは最後にファイルを閉じる際にエラーとなる
- 255 バイト (日本語で約 85 文字) を超える名前のファイルやフォルダは、一覧には表示されるが Linux の制限で開けない
- 同じフォルダに同じ名前のファイルがある場合は `name (2).ext` のように表示される
- 名前に含まれる `/` は `／` (全角) で表示される
- 同じ画像でも別のファイルとしてアップロードされる
- Web など別の場所での変更が反映されるまで、最大で 60 秒かかる (`--list-ttl` の2倍)
  - カーネルの名前のキャッシュと一覧のキャッシュがそれぞれ `--list-ttl` の間有効なため

## レート制限

Misskey には API ごとの回数制限がある。主なものは次のとおり。

- ファイルのアップロード (`drive/files/create`) : 1 時間に 120 回
- フォルダの作成 (`drive/folders/create`) : 1 時間に 10 回

制限に達した場合、解除まで 5 秒以内であれば、解除を待ってから操作が続けられる。
そうでなければ待たずに操作が失敗し、ファイルマネージャーには「リソースが一時的に利用できません」と表示される。

解除までの時間は標準エラー出力 (systemd では `journalctl --user -u midrive`) へ次のように表示される。

```
drive/folders/create: レート制限のため失敗させます (解除まで 37m13s)
```

解除されたら、失敗したコピーやフォルダの作成をやり直すこと。

サーバーエラー (5xx) が返っても、アップロードは送り直されない。
保存済みでもエラーが返ることがあり、送り直すと同じファイルが二重にできるためである。
アップロードはファイルを閉じるときに送られるため、このエラーは
`cp` などが最後にファイルを閉じたときに「入出力エラー」として表示される。
このエラーが出た場合は、Web でドライブを開いてファイルが保存されているか確認し、保存されていなければコピーをやり直すこと。

## アンインストール

自動マウントを有効にしている場合は、以下を実行する。

```sh
systemctl --user disable --now midrive.service
rm ~/.config/systemd/user/midrive.service
systemctl --user daemon-reload
```

続けて、設定とバイナリ、キャッシュを削除する。

```sh
midrive logout
rm ~/.local/bin/midrive
rm -r ~/.cache/midrive
```

サーバー側のトークンは有効なまま残るため、不要であれば Misskey の設定画面から取り消すこと。

## 開発

### テスト

リポジトリの最上位で以下を実行する。

```sh
go test ./...
```

- Misskey サーバーの代わりにテスト用の偽サーバーが使用される
- `internal/drivefs` のテストは実際に FUSE でマウントするため FUSE3 が必要

### リリース

コミット済みの状態で以下を実行する。
`vX.Y.Z` はリリースするバージョンに置き換える。

```sh
git tag vX.Y.Z
git push origin vX.Y.Z
CGO_ENABLED=0 go build -trimpath -o midrive-linux-amd64 ./cmd/midrive
gh release create vX.Y.Z midrive-linux-amd64
```

`CGO_ENABLED=0` を付けると静的リンクのバイナリになり、glibc の版が違う PC でも動く。
バージョンはタグから埋め込まれる。タグのないコミットでビルドすると
`v0.0.0-20261220093000-4362729abcde` のような形式となり、未コミットの変更があると末尾に `+dirty` が付く。
