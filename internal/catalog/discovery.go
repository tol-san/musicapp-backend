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
	"github.com/jackc/pgx/v5"

	"musicapp/internal/platform/cache"
	"musicapp/internal/platform/httpx"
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

func (s *Service) cached(w http.ResponseWriter, r *http.Request, name string, load func() (any, error)) {
	ctx := r.Context()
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
			key = prefix + version + ":" + name
			if data, err := client.Get(ctx, key).Bytes(); err == nil && json.Valid(data) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write(data)
				return
			}
		}
	}
	value, err := load()
	if err == nil && key != "" {
		if data, e := json.Marshal(value); e == nil {
			s.cache.Client.Set(ctx, key, data, time.Minute)
		}
	}
	respond(w, 200, value, err)
}

type chartTrack struct {
	ID       int64  `json:"id"`
	Title    string `json:"title"`
	Artists  string `json:"artists"`
	Duration int    `json:"duration_sec"`
	Plays    int64  `json:"plays"`
}

func (s *Service) chart(trending bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name := "top"
		if trending {
			name = "trending"
		}
		s.cached(w, r, name, func() (any, error) {
			rows, err := s.db.Query(r.Context(), `
 WITH ranked AS (
 SELECT t.id,t.title,t.duration_sec,count(*) AS plays
 FROM plays p JOIN published_tracks t ON t.id=p.track_id
 WHERE NOT $1::boolean OR p.played_at>now()-interval '24 hours'
 GROUP BY t.id,t.title,t.duration_sec ORDER BY plays DESC,t.id DESC LIMIT 50
 )
 SELECT t.id,t.title,coalesce((SELECT string_agg(a.name,', ' ORDER BY ta.role='main' DESC,a.name)
 FROM track_artists ta JOIN artists a ON a.id=ta.artist_id WHERE ta.track_id=t.id),''),t.duration_sec,t.plays
 FROM ranked t ORDER BY plays DESC,t.id DESC`, trending)
			if err != nil {
				return nil, err
			}
			return pgx.CollectRows(rows, pgx.RowToStructByPos[chartTrack])
		})
	}
}

func (s *Service) artist(w http.ResponseWriter, r *http.Request) {
	artistID := id(r)
	if artistID <= 0 {
		respond(w, 0, nil, pgx.ErrNoRows)
		return
	}
	s.cached(w, r, fmt.Sprintf("artist:%d", artistID), func() (any, error) {
		var page struct {
			Artist
			Image  *string `json:"image_url"`
			Tracks []Track `json:"tracks"`
		}
		ctx := r.Context()
		err := s.db.QueryRow(ctx, "SELECT id,name,coalesce(username,''),coalesce(bio,''),image_url FROM artists WHERE id=$1", artistID).Scan(&page.ID, &page.Name, &page.Username, &page.Bio, &page.Image)
		if err != nil {
			return nil, err
		}
		rows, err := s.db.Query(ctx, `SELECT `+fields+` FROM published_tracks t WHERE EXISTS
 (SELECT 1 FROM track_artists ta WHERE ta.track_id=t.id AND ta.artist_id=$1)
 ORDER BY published_at DESC,id DESC LIMIT 50`, artistID)
		if err != nil {
			return nil, err
		}
		page.Tracks, err = pgx.CollectRows(rows, pgx.RowToStructByPos[Track])
		return page, err
	})
}

// New releases are published tracks, including singles and album tracks.
func (s *Service) newReleases(w http.ResponseWriter, r *http.Request) {
	limit, offset, ok := httpx.Page(w, r)
	if !ok {
		return
	}
	rows, err := s.db.Query(r.Context(), `
 SELECT to_jsonb(t)||jsonb_build_object('published_at',p.published_at)
 FROM published_tracks p JOIN library_tracks t ON t.id=p.id
 ORDER BY p.published_at DESC,p.id DESC LIMIT $1 OFFSET $2`, limit, offset)
	if err != nil {
		respond(w, 0, nil, err)
		return
	}
	items, err := pgx.CollectRows(rows, pgx.RowTo[json.RawMessage])
	respond(w, 200, items, err)
}
