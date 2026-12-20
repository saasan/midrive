package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/saasan/midrive/internal/auth"
	"github.com/saasan/midrive/internal/config"
	"github.com/saasan/midrive/internal/misskey"
)

const revokeHint = "サーバー側のトークンは有効なまま残ります。不要であれば Misskey の設定画面から取り消してください。"

func runLogout(args []string, stdout io.Writer) error {
	fl := flag.NewFlagSet("logout", flag.ContinueOnError)
	if err := parseFlags(fl, "logout", args, stdout); err != nil {
		return err
	}
	if fl.NArg() != 0 {
		return usageError{cmd: "logout", msg: "logout に引数は指定できません"}
	}
	path, err := config.DefaultPath()
	if err != nil {
		return err
	}
	existed, err := config.Remove(path)
	if err != nil {
		return err
	}
	if !existed {
		fmt.Fprintln(stdout, "ログインしていません")
		return nil
	}
	fmt.Fprintln(stdout, "ログアウトしました")
	fmt.Fprintln(stdout, revokeHint)
	return nil
}

func runStatus(args []string, stdout io.Writer) error {
	fl := flag.NewFlagSet("status", flag.ContinueOnError)
	if err := parseFlags(fl, "status", args, stdout); err != nil {
		return err
	}
	if fl.NArg() != 0 {
		return usageError{cmd: "status", msg: "status に引数は指定できません"}
	}
	path, err := config.DefaultPath()
	if err != nil {
		return err
	}
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	if cfg.Token == "" {
		return errNotLoggedIn
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	user, err := auth.VerifyToken(ctx, misskey.New(cfg.Host, cfg.Token))
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "ホスト: %s\nユーザー: @%s\n", cfg.Host, user.Username)
	return nil
}
