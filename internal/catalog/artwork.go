package catalog

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"image"
	"image/jpeg"
	_ "image/png"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"musicapp/internal/platform/httpx"
	storedb "musicapp/internal/platform/mysqlstore"
	"musicapp/internal/platform/storage"
)

type ArtworkStore struct {
	client         *storage.Client
	bucket, origin string
}

func (s *Service) WithArtwork(client *storage.Client, bucket, origin string) *Service {
	if origin != "" {
		s.art = &ArtworkStore{client, bucket, strings.TrimRight(origin, "/")}
	}
	return s
}

var artKey = regexp.MustCompile(`^artwork/[A-Z2-7]{26}\.jpg$`)

func (a *ArtworkStore) discard(ctx context.Context, old *string) {
	if a == nil || old == nil {
		return
	}
	key, ok := strings.CutPrefix(*old, a.origin+"/")
	if !ok || !artKey.MatchString(key) {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := a.client.Delete(ctx, a.bucket, key); err != nil {
		slog.Warn("artwork cleanup", "err", err)
	}
}

// Decode before storage and re-encode to strip untrusted metadata and trailing bytes.
func artwork(w http.ResponseWriter, r *http.Request) []byte {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 5<<20))
	if err != nil {
		httpx.Error(w, 413, "artwork must be at most 5 MiB")
		return nil
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != "jpeg" && format != "png") || cfg.Width > 4096 || cfg.Height > 4096 || cfg.Width*cfg.Height > 8000000 {
		httpx.Error(w, 415, "expected JPEG or PNG, up to 4096 pixels per side and 8 megapixels")
		return nil
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		httpx.Error(w, 400, "invalid image")
		return nil
	}
	var buf bytes.Buffer
	if err = jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		httpx.Error(w, 400, "invalid image")
		return nil
	}
	return buf.Bytes()
}

type artworkTarget int

const (
	artistImage artworkTarget = iota
	listenerAvatar
	albumCover
	trackCover
)

func (s *Service) uploadArtwork(target artworkTarget) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.art == nil {
			httpx.Error(w, 503, "artwork storage unavailable")
			return
		}
		if !s.cache.Allow(w, r, "artwork", strconv.FormatInt(uid(r), 10), 20, time.Hour) {
			return
		}
		ctx := r.Context()
		lookup := "SELECT image_url FROM artists WHERE owner_id=$1"
		update := "UPDATE artists SET image_url=$1 WHERE owner_id=$2"
		field := "image_url"
		args := []any{uid(r)}
		switch target {
		case listenerAvatar:
			lookup = "SELECT avatar_url FROM users WHERE id=$1"
			update = "UPDATE users SET avatar_url=$1 WHERE id=$2"
			field = "avatar_url"
		case albumCover:
			lookup = "SELECT cover_url FROM albums WHERE artist_id=(SELECT id FROM artists WHERE owner_id=$1) AND id=$2"
			update = "UPDATE albums SET cover_url=$1 WHERE artist_id=(SELECT id FROM artists WHERE owner_id=$2) AND id=$3"
			field = "cover_url"
			args = append(args, id(r))
		case trackCover:
			lookup = "SELECT cover_url FROM tracks WHERE owner_id=$1 AND id=$2 AND removed_at IS NULL"
			update = "UPDATE tracks SET cover_url=$1 WHERE owner_id=$2 AND id=$3 AND removed_at IS NULL"
			field = "cover_url"
			args = append(args, id(r))
		}
		var old *string
		if err := s.db.QueryRow(ctx, lookup, args...).Scan(&old); err != nil {
			respond(w, 0, nil, err)
			return
		}
		data := artwork(w, r)
		if data == nil {
			return
		}
		key := "artwork/" + rand.Text() + ".jpg"
		url := s.art.origin + "/" + key
		if err := s.art.client.Upload(ctx, s.art.bucket, key, "image/jpeg", data); err != nil {
			respond(w, 0, nil, err)
			return
		}
		err := storedb.BeginFunc(ctx, s.db, func(tx storedb.Tx) error {
			if err := tx.QueryRow(ctx, lookup+" FOR UPDATE", args...).Scan(&old); err != nil {
				return err
			}
			tag, err := tx.Exec(ctx, update, append([]any{url}, args...)...)
			if err == nil && tag.RowsAffected() == 0 {
				return storedb.ErrNoRows
			}
			return err
		})
		if err != nil {
			if errors.Is(err, storedb.ErrNoRows) {
				s.art.discard(ctx, &url)
			}
			respond(w, 0, nil, err)
			return
		}
		if target != listenerAvatar {
			s.invalidate(ctx)
		}
		s.art.discard(ctx, old)
		httpx.JSON(w, 200, map[string]string{field: url})
	}
}

func (s *Service) removeAvatar(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var old *string
	err := storedb.BeginFunc(ctx, s.db, func(tx storedb.Tx) error {
		if err := tx.QueryRow(ctx, "SELECT avatar_url FROM users WHERE id=$1 FOR UPDATE", uid(r)).Scan(&old); err != nil {
			return err
		}
		if old == nil {
			return nil
		}
		if s.art == nil {
			return errors.New("artwork storage unavailable")
		}
		_, err := tx.Exec(ctx, "UPDATE users SET avatar_url=NULL WHERE id=$1", uid(r))
		return err
	})
	if err != nil {
		respond(w, 0, nil, err)
		return
	}
	s.art.discard(ctx, old)
	httpx.JSON(w, 200, map[string]any{"avatar_url": nil})
}
