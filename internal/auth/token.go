package auth

import (
	"context"
	"fmt"

	"github.com/saasan/midrive/internal/misskey"
)

// write:drive は副作用なしには確かめられないので確認しない。
func VerifyToken(ctx context.Context, c *misskey.Client) (misskey.User, error) {
	u, err := c.I(ctx)
	if err != nil {
		return misskey.User{}, fmt.Errorf("トークンを確認できません: %w", err)
	}
	if _, err := c.Drive(ctx); err != nil {
		return misskey.User{}, fmt.Errorf("ドライブにアクセスできません (read:drive が必要): %w", err)
	}
	return u, nil
}
