package auth

import (
	"context"
	"errors"

	"musicapp/internal/platform/cache"
	storedb "musicapp/internal/platform/mysqlstore"
)

func (s *Service) WithCache(c *cache.Store) *Service { s.cache = c; return s }

// MySQL is the only authority for active sessions. A stale positive Redis
// entry must never restore access after logout or password reset.
func (s *Service) UserByToken(ctx context.Context, raw string) (User, error) {
	var u User
	err := s.db.QueryRow(ctx, `SELECT u.id,u.email,u.display_name,u.bio,u.avatar_url
 FROM sessions s JOIN users u ON u.id=s.user_id
 WHERE s.token_hash=$1 AND s.revoked_at IS NULL AND s.expires_at>now(6)`, tokenHash(raw)).
		Scan(&u.ID, &u.Email, &u.DisplayName, &u.Bio, &u.AvatarURL)
	if errors.Is(err, storedb.ErrNoRows) {
		return User{}, ErrUnauthorized
	}
	return u, err
}

func (s *Service) Logout(ctx context.Context, raw string) error {
	_, err := s.db.Exec(ctx, "UPDATE sessions SET revoked_at=now(6) WHERE token_hash=$1 AND revoked_at IS NULL", tokenHash(raw))
	return err
}
