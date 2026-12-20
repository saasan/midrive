package drivefs

import (
	"context"
	"log"
	"sync"
	"syscall"
	"time"

	"github.com/saasan/midrive/internal/misskey"
)

const profileTTL = 30 * time.Second

// protector は、ノート・チャットに添付されたファイルと現在のアイコン・バナーの削除を拒む。
// 確認できなかったときも削除を許さない。画像を失うより削除に失敗する方がましなため。
type protector struct {
	client *misskey.Client
	now    func() time.Time

	mu        sync.Mutex
	profile   misskey.User
	fetchedAt time.Time
}

func newProtector(c *misskey.Client) *protector {
	return &protector{client: c, now: time.Now}
}

func (p *protector) check(ctx context.Context, fileID string) syscall.Errno {
	for _, attached := range []func(context.Context, string) (bool, error){
		p.client.HasAttachedNotes,
		p.client.HasAttachedChatMessages,
	} {
		yes, err := attached(ctx, fileID)
		if err != nil {
			return refuseUnchecked(fileID, err)
		}
		if yes {
			return syscall.EPERM
		}
	}
	profile, err := p.currentProfile(ctx)
	if err != nil {
		return refuseUnchecked(fileID, err)
	}
	if isID(profile.AvatarID, fileID) || isID(profile.BannerID, fileID) {
		return syscall.EPERM
	}
	return 0
}

// 割り込みは EINTR のまま返す。理由は toErrno と同じ。それ以外は Misskey の理由によらず EIO にする。
func refuseUnchecked(fileID string, err error) syscall.Errno {
	if errno := toErrno(err); errno == syscall.EINTR {
		return errno
	}
	log.Printf("midrive: refusing to delete %s because its attachments could not be checked: %v", fileID, err)
	return syscall.EIO
}

func (p *protector) currentProfile(ctx context.Context) (misskey.User, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.fetchedAt.IsZero() && p.now().Sub(p.fetchedAt) < profileTTL {
		return p.profile, nil
	}
	// 取ったプロフィールは他の削除とも共有するので、一つの要求への FUSE の割り込みで失敗させない。
	profile, err := p.client.I(context.WithoutCancel(ctx))
	if err != nil {
		return misskey.User{}, err
	}
	p.profile = profile
	p.fetchedAt = p.now()
	return profile, nil
}

func isID(id *string, want string) bool {
	return id != nil && *id == want
}
