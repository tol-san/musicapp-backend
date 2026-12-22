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
	"musicapp/internal/platform/httpx"
	"musicapp/internal/trackinfo"
)

func (s *Service) WithCache(c *cache.Store) *Service { s.cache = c; return s }

func (s *Service) discoveryRoutes(r chi.Router) {
	s.homeRoutes(r)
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
	// Do not hide the first play in a new market behind an empty cached chart.
	if err == nil && key != "" && string(data) != "[]" {
		s.cache.Client.Set(ctx, key, []byte(data), time.Minute)
	}
	return data, err
}

const chartItems = `SELECT JSON_MERGE_PRESERVE(` + trackinfo.Card + `,JSON_OBJECT('plays',ranked.plays))
 FROM JSON_TABLE($2,'$[*]' COLUMNS(id BIGINT PATH '$.id',plays BIGINT PATH '$.plays')) ranked
 JOIN published_tracks t ON t.id=ranked.id ORDER BY ranked.plays DESC,t.id DESC LIMIT $3 OFFSET $4`

func (s *Service) chartRanks(ctx context.Context, trending bool, market string) (json.RawMessage, error) {
	name := "top"
	if trending {
		name = "trending:" + market
	}
	return s.ranking(ctx, name, `SELECT coalesce(JSON_ARRAYAGG(JSON_OBJECT('id',ranked.id,'plays',ranked.plays)),JSON_ARRAY()) FROM (
 SELECT t.id,count(*) AS plays FROM plays p JOIN published_tracks t ON t.id=p.track_id
 WHERE (NOT $1 OR p.played_at>now(6)-INTERVAL 24 hour)
 AND ($2='' OR p.country_code=$2)
 GROUP BY t.id ORDER BY plays DESC,t.id DESC LIMIT 50) ranked`, trending, market)
}

func (s *Service) chart(trending bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var market string
		limit, offset, ok := httpx.Page(w, r)
		if !ok {
			return
		}
		if !r.URL.Query().Has("limit") {
			limit = 50
		}
		if trending {
			market, ok = httpx.Market(w, r)
			if !ok {
				return
			}
		}
		ranks, err := s.chartRanks(r.Context(), trending, market)
		if err != nil {
			respond(w, 0, nil, err)
			return
		}
		s.list(w, r, chartItems, uid(r), ranks, limit, offset)
	}
}

func (s *Service) artist(w http.ResponseWriter, r *http.Request) {
	artistID := id(r)
	ranks, err := s.ranking(r.Context(), fmt.Sprintf("artist:%d", artistID), `SELECT coalesce(JSON_ARRAYAGG(ranked.id),JSON_ARRAY()) FROM (
 SELECT t.id FROM published_tracks t JOIN track_artists ta ON ta.track_id=t.id
 WHERE ta.artist_id=$1 ORDER BY published_at DESC,t.id DESC LIMIT 50) ranked`, artistID)
	if err != nil {
		respond(w, 0, nil, err)
		return
	}
	s.one(w, r, `SELECT JSON_MERGE_PRESERVE(`+artistJSON+`,JSON_OBJECT(
 'monthly_listeners',(SELECT count(DISTINCT p.user_id) FROM track_artists ta
   JOIN published_tracks pt ON pt.id=ta.track_id JOIN plays p ON p.track_id=pt.id
   WHERE ta.artist_id=a.id AND p.played_at>=now(6)-INTERVAL 28 DAY AND p.played_at<now(6)),
 'track_count',(SELECT count(*) FROM track_artists ta JOIN published_tracks pt ON pt.id=ta.track_id WHERE ta.artist_id=a.id),
 'first_release_year',(SELECT year(min(coalesce(pt.release_date,date(pt.published_at)))) FROM track_artists ta
   JOIN published_tracks pt ON pt.id=ta.track_id WHERE ta.artist_id=a.id),
 'album_count',(SELECT count(*) `+visibleAlbums+` AND al.artist_id=$2),
 'tracks',coalesce((
 SELECT CAST(CONCAT('[',GROUP_CONCAT(`+trackinfo.Card+` ORDER BY t.published_at DESC,t.id DESC),']') AS JSON)
 FROM published_tracks t WHERE t.id IN (SELECT j.id FROM JSON_TABLE($3,'$[*]' COLUMNS(id BIGINT PATH '$')) j)
 ),JSON_ARRAY()))) FROM artists a WHERE a.id=$2`, uid(r), artistID, ranks)
}
