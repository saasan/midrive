// midrive は Misskey のドライブを FUSE でマウントする。
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/hanwen/go-fuse/v2/fuse"
	"golang.org/x/term"

	"github.com/saasan/midrive/internal/auth"
	"github.com/saasan/midrive/internal/cache"
	"github.com/saasan/midrive/internal/config"
	"github.com/saasan/midrive/internal/drivefs"
	"github.com/saasan/midrive/internal/misskey"
)

// systemd の RestartPreventExitStatus と対応する。どちらも再起動しても直らない。
const (
	exitUsage       = 2
	exitNotLoggedIn = 3
)

var errNotLoggedIn = errors.New("ログインしていません。先に midrive login を実行してください")

const (
	unmountRetries   = 6
	unmountRetryWait = 500 * time.Millisecond
)

const (
	defaultCacheSize = "2GiB"
	defaultListTTL   = 30 * time.Second
	defaultTransfers = 4
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	err := dispatch(args, stdin, stdout, stderr)
	var uerr usageError
	switch {
	case err == nil, errors.Is(err, errHelpShown):
		return 0
	case errors.As(err, &uerr):
		if uerr.msg != "" {
			fmt.Fprintf(stderr, "%s\n\n", uerr.msg)
		}
		writeUsage(stderr, uerr.cmd)
		return exitUsage
	case errors.Is(err, errNotLoggedIn):
		fmt.Fprintln(stderr, err)
		return exitNotLoggedIn
	default:
		fmt.Fprintln(stderr, err)
		return 1
	}
}

func dispatch(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return usageError{}
	}
	switch args[0] {
	case "-h", "--help":
		writeOverview(stdout)
		return nil
	case "--version":
		return runVersion(args[1:], stdout)
	case "help":
		return runHelp(args[1:], stdout)
	case "version":
		return runVersion(args[1:], stdout)
	case "login":
		return runLogin(args[1:], stdin, stdout, stderr)
	case "logout":
		return runLogout(args[1:], stdout)
	case "status":
		return runStatus(args[1:], stdout)
	case "mount":
		return runMount(args[1:], stdout, stderr)
	default:
		return usageError{msg: "不明なコマンド: " + args[0]}
	}
}

// フラグの説明は help.go の commands に書く。FlagSet の説明文は表示しないので空にする。
func runLogin(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	fl := flag.NewFlagSet("login", flag.ContinueOnError)
	host := fl.String("host", config.DefaultHost, "")
	useToken := fl.Bool("token", false, "")
	if err := parseFlags(fl, "login", args, stdout); err != nil {
		return err
	}

	// トークンの入力中は NotifyContext を入れない: ReadPassword は ISIG を残すので、
	// 先に入れると Ctrl+C が握りつぶされて入力を中断できなくなる。
	var token string
	var err error
	if *useToken {
		token, err = readToken(stdin, stderr)
		if err != nil {
			return err
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if !*useToken {
		base := *host
		if !strings.Contains(base, "://") {
			base = "https://" + base
		}
		token, err = auth.LoginMiAuth(ctx, base, openBrowser, stderr)
		if err != nil {
			return err
		}
	}

	user, err := auth.VerifyToken(ctx, misskey.New(*host, token))
	if err != nil {
		return fmt.Errorf("トークンを確認できませんでした: %w", err)
	}
	path, err := config.DefaultPath()
	if err != nil {
		return err
	}
	if err := config.Save(path, config.Config{Host: *host, Token: token}); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "ログインしました: @%s\n", user.Username)
	return nil
}

func openBrowser(url string) error {
	cmd := exec.Command("xdg-open", url)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func readToken(stdin io.Reader, stderr io.Writer) (string, error) {
	var line string
	if f, ok := stdin.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		fmt.Fprint(stderr, "アクセストークン: ")
		b, err := term.ReadPassword(int(f.Fd()))
		fmt.Fprintln(stderr)
		if err != nil {
			return "", err
		}
		line = string(b)
	} else {
		s, err := bufio.NewReader(stdin).ReadString('\n')
		if err != nil && (err != io.EOF || s == "") {
			return "", fmt.Errorf("トークンを読み取れませんでした: %w", err)
		}
		line = s
	}
	token := strings.TrimSpace(line)
	if token == "" {
		return "", errors.New("トークンが空です")
	}
	return token, nil
}

func runMount(args []string, stdout, stderr io.Writer) error {
	fl := flag.NewFlagSet("mount", flag.ContinueOnError)
	sizeFlag := fl.String("cache-size", defaultCacheSize, "")
	ttl := fl.Duration("list-ttl", defaultListTTL, "")
	if err := parseFlags(fl, "mount", args, stdout); err != nil {
		return err
	}
	if fl.NArg() != 1 {
		return usageError{cmd: "mount", msg: "マウント先のディレクトリを 1 つ指定してください"}
	}
	dir := fl.Arg(0)
	cacheSize, err := parseSize(*sizeFlag)
	if err != nil {
		return err
	}
	if *ttl <= 0 {
		return fmt.Errorf("--list-ttl は正の時間にしてください: %v", *ttl)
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

	client := misskey.New(cfg.Host, cfg.Token)
	meta, err := client.Meta(ctx)
	if err != nil {
		return fmt.Errorf("サーバー情報を取得できませんでした: %w", err)
	}
	hostDir, err := hostCacheDir(client.Host())
	if err != nil {
		return err
	}
	contentCache, err := cache.NewContentCache(hostDir, cacheSize)
	if err != nil {
		return err
	}

	uploadDir := filepath.Join(hostDir, "uploads")
	if err := removeStaleUploads(uploadDir); err != nil {
		return err
	}

	server, err := drivefs.Mount(dir, drivefs.Options{
		Client:      client,
		Cache:       contentCache,
		ListTTL:     *ttl,
		Uploads:     defaultTransfers,
		Downloads:   defaultTransfers,
		MaxFileSize: meta.MaxFileSize,
		// 中身キャッシュの退避はサブディレクトリを見ないので、アップロード途中の一時ファイルは消されない。
		TempDir: uploadDir,
		UID:     uint32(os.Getuid()),
		GID:     uint32(os.Getgid()),
	})
	if err != nil {
		return fmt.Errorf("マウントできませんでした: %w", err)
	}

	waited := make(chan struct{})
	go func() {
		server.Wait()
		close(waited)
	}()
	select {
	case <-ctx.Done():
		unmount(dir, server, waited, stderr)
	case <-waited:
	}
	return nil
}

// 使用中 (EBUSY) だと Unmount は失敗する。何も試さず終了すると、
// 「Transport endpoint is not connected」のマウントポイントが残る。
func unmount(dir string, server *fuse.Server, waited <-chan struct{}, stderr io.Writer) {
	var err error
	for i := 0; i < unmountRetries; i++ {
		if err = server.Unmount(); err == nil {
			<-waited
			return
		}
		time.Sleep(unmountRetryWait)
	}
	fmt.Fprintf(stderr, "アンマウントできなかったため、遅延アンマウントします: %v\n", err)
	if out, lerr := exec.Command("fusermount3", "-u", "-z", dir).CombinedOutput(); lerr != nil {
		fmt.Fprintf(stderr, "遅延アンマウントにも失敗しました: %v: %s\n", lerr, out)
		return
	}
	fmt.Fprintln(stderr, "遅延アンマウントしました。使用中のファイルが閉じられると切り離されます")
}

func removeStaleUploads(dir string) error {
	stale, err := filepath.Glob(filepath.Join(dir, "upload-*"))
	if err != nil {
		return err
	}
	for _, p := range stale {
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func hostCacheDir(host string) (string, error) {
	base := os.Getenv("XDG_CACHE_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(home, ".cache")
	}
	return filepath.Join(base, "midrive", host), nil
}

var sizeUnits = []struct {
	suffix string
	factor int64
}{
	{"TiB", 1 << 40}, {"GiB", 1 << 30}, {"MiB", 1 << 20}, {"KiB", 1 << 10},
}

func parseSize(s string) (int64, error) {
	factor := int64(1)
	num := s
	for _, u := range sizeUnits {
		if strings.HasSuffix(s, u.suffix) {
			factor = u.factor
			num = strings.TrimSuffix(s, u.suffix)
			break
		}
	}
	n, err := strconv.ParseInt(strings.TrimSpace(num), 10, 64)
	if err != nil || n <= 0 || n > math.MaxInt64/factor {
		return 0, fmt.Errorf("サイズが正しくありません: %q (例: 2GiB, 500MiB, バイト数)", s)
	}
	return n * factor, nil
}
