package catalog

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"musicapp/internal/platform/cache"
	"musicapp/internal/trackinfo"
)

func (s *Service) WithCache(c *cache.Store) *Service { s.cache = c; return s }

func (s *Service) discoveryRoutes(r chi.Router) {
	r.Get("/tracks/top", s.chart(false))
	r.Get("/tracks/new-releases", s.newReleases)
	r.Get("/tracks/trending", s.chart(true))
	r.Get("/artists/{id}", s.artist)
}

// Retire an entire generation so a concurrent cache miss cannot refill a
// just-invalidated entry. Old entries expire independently.
func (s *Service) invalidate(ctx context.Context) {
	if s.cache == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()
	if err := s.cache.Client.Del(ctx, s.cache.Prefix+"catalog:version").Err(); err != nil {
		slog.Warn("catalog cache invalidation failed", "err", err)
	}
}

// Cache only listener-independent rankings. Recheck visibility and likes on every read.
func (s *Service) ranking(ctx context.Context, name, query string, args ...any) (json.RawMessage, error) {
	var key string
	if s.cache != nil {
		prefix := s.cache.Prefix + "catalog:"
		client := s.cache.Client
		version, err := client.Get(ctx, prefix+"version").Result()
		if err != nil {
			version = rand.Text()
			if !client.SetNX(ctx, prefix+"version", version, 24*time.Hour).Val() {
				version = ""
			}
		}
		if version != "" {
			key = prefix + version + ":rank:" + name
			if data, err := client.Get(ctx, key).Bytes(); err == nil && json.Valid(data) {
				return data, nil
			}
		}
	}
	var data json.RawMessage
	err := s.db.QueryRow(ctx, query, args...).Scan(&data)
	if err == nil && key != "" {
		s.cache.Client.Set(ctx, key, []byte(data), time.Minute)
	}
	return data, err
}

func (s *Service) chart(trending bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name := "top"
		if trending {
			name = "trending"
		}
		ranks, err := s.ranking(r.Context(), name, `SELECT coalesce(jsonb_agg(ranked),'[]') FROM (
 SELECT t.id,count(*) AS plays FROM plays p JOIN published_tracks t ON t.id=p.track_id
 WHERE NOT $1::boolean OR p.played_at>now()-interval '24 hours'
 GROUP BY t.id ORDER BY plays DESC,t.id DESC LIMIT 50) ranked`, trending)
		if err != nil {
			respond(w, 0, nil, err)
			return
		}
		s.list(w, r, `SELECT `+trackinfo.Card+` || jsonb_build_object('plays',ranked.plays)
 FROM jsonb_to_recordset($2::jsonb) AS ranked(id bigint,plays bigint)
 JOIN published_tracks t ON t.id=ranked.id ORDER BY ranked.plays DESC,t.id DESC`, uid(r), ranks)
	}
}

func (s *Service) artist(w http.ResponseWriter, r *http.Request) {
	artistID := id(r)
	ranks, err := s.ranking(r.Context(), fmt.Sprintf("artist:%d", artistID), `SELECT coalesce(jsonb_agg(ranked.id),'[]') FROM (
 SELECT t.id FROM published_tracks t JOIN track_artists ta ON ta.track_id=t.id
 WHERE ta.artist_id=$1 ORDER BY published_at DESC,t.id DESC LIMIT 50) ranked`, artistID)
	if err != nil {
		respond(w, 0, nil, err)
		return
	}
	s.one(w, r, `SELECT `+artistJSON+` || jsonb_build_object('tracks',coalesce((
 SELECT jsonb_agg(`+trackinfo.Card+` ORDER BY t.published_at DESC,t.id DESC)
 FROM published_tracks t WHERE t.id IN (SELECT value::bigint FROM jsonb_array_elements_text($3::jsonb))
 ),'[]')) FROM artists a WHERE a.id=$2`, uid(r), artistID, ranks)
}
