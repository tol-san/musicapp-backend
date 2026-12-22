package catalog

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/go-chi/chi/v5"

	"musicapp/internal/platform/httpx"
	storedb "musicapp/internal/platform/mysqlstore"
	"musicapp/internal/trackinfo"
)

func (s *Service) browseRoutes(r chi.Router) {
	r.Get("/tracks", s.newReleases)
	r.Get("/albums", s.browseAlbums)
	r.Get("/albums/{id}", s.albumDetails)
	r.Get("/artists", s.browseArtists)
	r.Get("/artists/{id}/albums", s.artistAlbums)
	r.Get("/artists/{id}/top-tracks", s.artistTop)
	r.Get("/genres", s.tags("genres"))
	r.Get("/moods", s.tags("moods"))
	r.Get("/tracks/{id}/lyrics", s.lyrics)
	r.Get("/me/tracks/{id}/lyrics", s.lyricSource)
	r.Put("/me/tracks/{id}/lyrics", s.saveLyrics)
	r.Get("/tracks/{id}/similar", s.similar)
	r.Put("/me/playback", s.savePlayback)
	r.Get("/me/playback", s.playback)
}

func (s *Service) list(w http.ResponseWriter, r *http.Request, query string, args ...any) {
	rows, err := s.db.Query(r.Context(), query, args...)
	if err != nil {
		respond(w, 0, nil, err)
		return
	}
	items, err := storedb.CollectRows(rows, storedb.RowTo[json.RawMessage])
	respond(w, 200, items, err)
}

func (s *Service) one(w http.ResponseWriter, r *http.Request, query string, args ...any) {
	var data json.RawMessage
	err := s.db.QueryRow(r.Context(), query, args...).Scan(&data)
	respond(w, 200, data, err)
}

func (s *Service) newReleases(w http.ResponseWriter, r *http.Request) {
	limit, offset, ok := httpx.Page(w, r)
	if !ok {
		return
	}
	s.list(w, r, releasesSQL, uid(r), limit, offset)
}

func (s *Service) tags(table string) http.HandlerFunc {
	// Only the two static route registrations supply table names.
	return func(w http.ResponseWriter, r *http.Request) {
		s.list(w, r, `SELECT JSON_OBJECT('id',id,'name',name) FROM `+table+` ORDER BY name,id`)
	}
}

const artistJSON = `JSON_OBJECT('id',a.id,'name',a.name,'username',a.username,
 'image_url',a.image_url,'bio',coalesce(a.bio,''))`

func (s *Service) browseArtists(w http.ResponseWriter, r *http.Request) {
	limit, offset, ok := httpx.Page(w, r)
	if !ok {
		return
	}
	s.list(w, r, `SELECT `+artistJSON+` FROM artists a WHERE EXISTS (
 SELECT 1 FROM track_artists ta JOIN published_tracks p ON p.id=ta.track_id WHERE ta.artist_id=a.id)
 ORDER BY lower(a.name),a.id LIMIT $1 OFFSET $2`, limit, offset)
}

const albumJSON = `JSON_OBJECT('id',al.id,'title',al.title,'cover_url',al.cover_url,
 'release_date',al.release_date,'artist_id',al.artist_id,'artist',` + artistJSON + `,
 'track_count',(SELECT count(*) FROM published_tracks p WHERE p.album_id=al.id))`
const visibleAlbums = ` FROM albums al JOIN artists a ON a.id=al.artist_id
 WHERE al.published_at IS NOT NULL AND EXISTS(SELECT 1 FROM published_tracks p WHERE p.album_id=al.id)`

func (s *Service) browseAlbums(w http.ResponseWriter, r *http.Request) {
	s.albumList(w, r, nil)
}

func (s *Service) artistAlbums(w http.ResponseWriter, r *http.Request) {
	if s.hasArtist(w, r) {
		artistID := id(r)
		s.albumList(w, r, &artistID)
	}
}

func (s *Service) albumList(w http.ResponseWriter, r *http.Request, artist *int64) {
	limit, offset, ok := httpx.Page(w, r)
	if !ok {
		return
	}
	s.list(w, r, `SELECT `+albumJSON+visibleAlbums+` AND ($1 IS NULL OR a.id=$1)
 ORDER BY al.release_date DESC,al.id DESC LIMIT $2 OFFSET $3`, artist, limit, offset)
}

func (s *Service) albumDetails(w http.ResponseWriter, r *http.Request) {
	s.one(w, r, `SELECT JSON_MERGE_PRESERVE(`+albumJSON+`,JSON_OBJECT('tracks',(
 SELECT CAST(CONCAT('[',GROUP_CONCAT(`+trackinfo.Card+` ORDER BY t.track_number IS NULL,t.track_number,t.id),']') AS JSON)
 FROM published_tracks t WHERE t.album_id=al.id)))`+visibleAlbums+` AND al.id=$2`, uid(r), id(r))
}

func (s *Service) hasArtist(w http.ResponseWriter, r *http.Request) bool {
	var found int
	err := s.db.QueryRow(r.Context(), "SELECT 1 FROM artists WHERE id=$1", id(r)).Scan(&found)
	if err != nil {
		respond(w, 0, nil, err)
	}
	return err == nil
}

func (s *Service) artistTop(w http.ResponseWriter, r *http.Request) {
	limit, offset, ok := httpx.Page(w, r)
	if !ok || !s.hasArtist(w, r) {
		return
	}
	s.list(w, r, `SELECT JSON_MERGE_PRESERVE(`+trackinfo.Card+`,JSON_OBJECT('plays',ranked.plays))
 FROM (SELECT ta.track_id,count(p.id) AS plays FROM track_artists ta
 LEFT JOIN plays p ON p.track_id=ta.track_id WHERE ta.artist_id=$2 GROUP BY ta.track_id) ranked
 JOIN published_tracks t ON t.id=ranked.track_id
 ORDER BY ranked.plays DESC,t.published_at DESC,t.id DESC LIMIT $3 OFFSET $4`, uid(r), id(r), limit, offset)
}

func (s *Service) similar(w http.ResponseWriter, r *http.Request) {
	limit, offset, ok := httpx.Page(w, r)
	if !ok {
		return
	}
	// Build candidates from shared indexed relationships, not a scan of every song.
	s.one(w, r, `WITH signals AS (
 SELECT b.track_id,4 AS weight FROM track_artists a JOIN track_artists b USING(artist_id) WHERE a.track_id=$2
 UNION ALL SELECT b.track_id,2 FROM track_genres a JOIN track_genres b USING(genre_id) WHERE a.track_id=$2
 UNION ALL SELECT b.track_id,1 FROM track_moods a JOIN track_moods b USING(mood_id) WHERE a.track_id=$2
 UNION ALL SELECT b.track_id,3*s.score FROM track_artists a JOIN artist_similarity s USING(artist_id)
 JOIN track_artists b ON b.artist_id=s.similar_artist_id WHERE a.track_id=$2 AND s.score>0
 ), ranked AS (
 SELECT track_id,sum(weight) score FROM signals WHERE track_id<>$2 GROUP BY track_id
 )
 SELECT coalesce((SELECT CAST(CONCAT('[',GROUP_CONCAT(items.card ORDER BY items.score DESC,items.published_at DESC,items.id DESC),']') AS JSON)
 FROM (SELECT `+trackinfo.Card+` AS card, ranked.score,t.published_at,t.id
 FROM ranked JOIN published_tracks t ON t.id=ranked.track_id
 ORDER BY ranked.score DESC,t.published_at DESC,t.id DESC LIMIT $3 OFFSET $4) items),JSON_ARRAY())
 FROM published_tracks source WHERE source.id=$2`, uid(r), id(r), limit, offset)
}

// TrackCard also permits creators to inspect their own unpublished uploads.
func (s *Service) TrackCard(ctx context.Context, viewer, track int64) (json.RawMessage, error) {
	var data json.RawMessage
	err := s.db.QueryRow(ctx, `SELECT `+studioCard+` FROM tracks t WHERE t.id=$2 AND t.removed_at IS NULL
 AND t.owner_id=$1 UNION ALL SELECT `+trackinfo.Card+` FROM published_tracks t WHERE t.id=$2 AND NOT (t.owner_id <=> $1)`, viewer, track).Scan(&data)
	return data, err
}
