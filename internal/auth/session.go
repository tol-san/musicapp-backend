package auth

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"musicapp/internal/platform/cache"
	storedb "musicapp/internal/platform/mysqlstore"
)

func (s *Service) WithCache(c *cache.Store) *Service { s.cache = c; return s }

const sessionTTL = time.Minute
const revoked = "revoked"

type cachedSession struct {
	User    User
	Expires time.Time
}

func (s *Service) UserByToken(ctx context.Context, raw string) (User, error) {
	hash := tokenHash(raw)
	var key string
	if s.cache != nil {
		key = s.cache.Prefix + "session:" + hash
		value, err := s.cache.Client.Get(ctx, key).Result()
		if err == nil {
			if value == revoked {
				return User{}, ErrUnauthorized
			}
			var entry cachedSession
			if json.Unmarshal([]byte(value), &entry) == nil && entry.User.ID > 0 && time.Now().Before(entry.Expires) {
				return entry.User, nil
			}
		}
	}
	var entry cachedSession
	u := &entry.User
	err := s.db.QueryRow(ctx, `SELECT u.id,u.email,u.display_name,s.expires_at
 FROM sessions s JOIN users u ON u.id=s.user_id
 WHERE s.token_hash=$1 AND s.revoked_at IS NULL AND s.expires_at>now(6)`, hash).Scan(&u.ID, &u.Email, &u.DisplayName, &entry.Expires)
	if errors.Is(err, storedb.ErrNoRows) {
		return User{}, ErrUnauthorized
	}
	if err != nil {
		return User{}, err
	}
	if s.cache != nil {
		ttl := min(sessionTTL, time.Until(entry.Expires))
		if data, err := json.Marshal(entry); err == nil && ttl > time.Millisecond {
			// NX keeps a concurrent lookup from overwriting a revocation marker.
			s.cache.Client.SetNX(ctx, key, data, ttl)
		}
	}
	return *u, nil
}

// Write tombstones before committing revocations. If Redis is unreachable,
// roll back instead of reporting a successful logout while an old token works.
func (s *Service) revokeCached(ctx context.Context, hashes []string) error {
	if s.cache == nil || len(hashes) == 0 {
		return nil
	}
	pipe := s.cache.Client.Pipeline()
	for _, hash := range hashes {
		pipe.Set(ctx, s.cache.Prefix+"session:"+hash, revoked, 2*sessionTTL)
	}
	_, err := pipe.Exec(ctx)
	return err
}

func (s *Service) Logout(ctx context.Context, raw string) error {
	hash := tokenHash(raw)
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "UPDATE sessions SET revoked_at=now(6) WHERE token_hash=$1", hash); err != nil {
		return err
	}
	if err = s.revokeCached(ctx, []string{hash}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
