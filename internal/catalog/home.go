package catalog

import (
	"encoding/json"
	"net/http"

	"github.com/go-chi/chi/v5"

	"musicapp/internal/platform/httpx"
	storedb "musicapp/internal/platform/mysqlstore"
	"musicapp/internal/trackinfo"
)

func (s *Service) homeRoutes(r chi.Router) {
	r.Get("/home", s.home)
	r.Get("/me/top-artists", s.rankedList(topArtistsSQL, true))
	r.Get("/me/top-tracks", s.rankedList(topTracksSQL, true))
	r.Get("/albums/popular", s.rankedList(popularAlbumsSQL, false))
	r.Get("/artists/popular", s.rankedList(popularArtistsSQL, false))
	r.Get("/playlists/featured", s.rankedList(featuredSQL, false))
	r.Get("/genres/{id}/tracks", s.tagTracks("genres", "genre_id"))
	r.Get("/moods/{id}/tracks", s.tagTracks("moods", "mood_id"))
}

const releasesSQL = `SELECT ` + trackinfo.Card + ` FROM published_tracks t
 ORDER BY t.published_at DESC,t.id DESC LIMIT $2 OFFSET $3`

const topTracksSQL = `SELECT JSON_MERGE_PRESERVE(` + trackinfo.Card + `,JSON_OBJECT('plays',p.plays))
 FROM (SELECT track_id,count(*) plays,max(played_at) latest FROM plays WHERE user_id=$1 GROUP BY track_id) p
 JOIN published_tracks t ON t.id=p.track_id
 ORDER BY p.plays DESC,p.latest DESC,t.id DESC LIMIT $2 OFFSET $3`

const topArtistsSQL = `WITH listened AS (
 SELECT ta.artist_id,count(*) plays,max(p.played_at) latest
 FROM plays p JOIN published_tracks t ON t.id=p.track_id JOIN track_artists ta ON ta.track_id=t.id
 WHERE p.user_id=$1 GROUP BY ta.artist_id
 ), followed AS (SELECT artist_id,followed_at FROM artist_follows WHERE user_id=$1)
 SELECT JSON_MERGE_PRESERVE(` + artistJSON + `,JSON_OBJECT('plays',coalesce(l.plays,0),'is_following',CAST(IF(f.artist_id IS NOT NULL,'true','false') AS JSON)))
 FROM (SELECT artist_id FROM listened UNION SELECT artist_id FROM followed) ids JOIN artists a ON a.id=ids.artist_id LEFT JOIN listened l ON l.artist_id=a.id LEFT JOIN followed f ON f.artist_id=a.id
 ORDER BY l.plays DESC,f.followed_at DESC,l.latest DESC,a.id
 LIMIT $2 OFFSET $3`

const popularArtistsSQL = `SELECT JSON_MERGE_PRESERVE(` + artistJSON + `,JSON_OBJECT('plays',ranked.plays))
 FROM (SELECT ta.artist_id,count(*) plays FROM plays p JOIN published_tracks t ON t.id=p.track_id
 JOIN track_artists ta ON ta.track_id=t.id GROUP BY ta.artist_id
 ORDER BY plays DESC,ta.artist_id LIMIT $1 OFFSET $2) ranked
 JOIN artists a ON a.id=ranked.artist_id ORDER BY ranked.plays DESC,a.id`

const popularAlbumsSQL = `SELECT JSON_MERGE_PRESERVE(` + albumJSON + `,JSON_OBJECT('plays',ranked.plays))
 FROM (SELECT t.album_id,count(*) plays FROM plays p JOIN published_tracks t ON t.id=p.track_id
 WHERE t.album_id IS NOT NULL GROUP BY t.album_id
 ORDER BY plays DESC,t.album_id LIMIT $1 OFFSET $2) ranked
 JOIN albums al ON al.id=ranked.album_id JOIN artists a ON a.id=al.artist_id
 ORDER BY ranked.plays DESC,al.id`

const featuredSQL = `SELECT JSON_OBJECT('id',p.id,'name',p.name,'position',f.position,
 'track_count',songs.total,'cover_url',songs.cover)
 FROM public_featured_playlists f JOIN playlists p ON p.id=f.playlist_id
 CROSS JOIN LATERAL (
 SELECT count(*) total,(SELECT coalesce(song.cover_url,album.cover_url) FROM playlist_tracks item JOIN published_tracks song ON song.id=item.track_id LEFT JOIN albums album ON album.id=song.album_id WHERE item.playlist_id=p.id AND coalesce(song.cover_url,album.cover_url) IS NOT NULL ORDER BY item.position LIMIT 1) cover
 FROM playlist_tracks pt JOIN published_tracks t ON t.id=pt.track_id LEFT JOIN albums al ON al.id=t.album_id
 WHERE pt.playlist_id=p.id) songs
 WHERE songs.total>0 ORDER BY f.position LIMIT $1 OFFSET $2`

func (s *Service) rankedList(query string, personal bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		limit, offset, ok := httpx.Page(w, r)
		if !ok {
			return
		}
		if personal {
			s.list(w, r, query, uid(r), limit, offset)
			return
		}
		s.list(w, r, query, limit, offset)
	}
}

func (s *Service) tagTracks(table, field string) http.HandlerFunc {
	// Table and column names come exclusively from the static routes above.
	query := `SELECT coalesce((SELECT CAST(CONCAT('[',GROUP_CONCAT(items.card ORDER BY items.published_at DESC,items.id DESC),']') AS JSON)
 FROM (SELECT ` + trackinfo.Card + ` AS card,t.published_at,t.id
 FROM track_` + table + ` tags JOIN published_tracks t ON t.id=tags.track_id
 WHERE tags.` + field + `=$2 ORDER BY t.published_at DESC,t.id DESC LIMIT $3 OFFSET $4) items),JSON_ARRAY())
 FROM ` + table + ` WHERE id=$2`
	return func(w http.ResponseWriter, r *http.Request) {
		limit, offset, ok := httpx.Page(w, r)
		if !ok {
			return
		}
		s.one(w, r, query, uid(r), id(r), limit, offset)
	}
}

type homeSection struct {
	Key   string            `json:"key"`
	Title string            `json:"title"`
	Type  string            `json:"type"`
	Items []json.RawMessage `json:"items"`
}

type shelf struct {
	key, title, kind, query string
	args                    []any
}

func (s *Service) home(w http.ResponseWriter, r *http.Request) {
	market, ok := httpx.Market(w, r)
	if !ok {
		return
	}
	limit, offset, ok := httpx.Page(w, r)
	if !ok {
		return
	}
	viewer := uid(r)
	const size = 8
	personal := []any{viewer, size, 0}
	global := []any{size, 0}
	trendingTitle := "Trending"
	if market != "" {
		trendingTitle += " in " + market
	}
	shelves := []shelf{
		{"recently_played", "Recently Played", "tracks", trackinfo.Recent, personal},
		{"new_releases", "New Releases", "tracks", releasesSQL, personal},
		{"top_artists", "Your Favorite Artists", "artists", topArtistsSQL, personal},
		{"top_tracks", "Your Most Played", "tracks", topTracksSQL, personal},
		{"trending", trendingTitle, "tracks", chartItems, nil},
		{"featured_playlists", "Featured Playlists", "playlists", featuredSQL, global},
		{"popular_artists", "Popular Artists", "artists", popularArtistsSQL, global},
		{"popular_albums", "Popular Albums", "albums", popularAlbumsSQL, global},
		{"moods", "Mood & Activity", "moods", `SELECT JSON_OBJECT('id',id,'name',name) FROM moods ORDER BY name,id LIMIT $1 OFFSET $2`, global},
		{"genres", "Explore Genres", "genres", `SELECT JSON_OBJECT('id',id,'name',name) FROM genres ORDER BY name,id LIMIT $1 OFFSET $2`, global},
	}
	start := min(offset, len(shelves))
	end := min(start+limit, len(shelves))
	var next *int
	if end < len(shelves) {
		next = &end
	}
	// Paginate by stable section slots. Empty sections stay empty for new listeners.
	page := shelves[start:end]
	sections := make([]homeSection, 0, len(page))

	for _, section := range page {
		if section.key == "trending" {
			ranks, err := s.chartRanks(r.Context(), true, market)
			if err != nil {
				respond(w, 0, nil, err)
				return
			}
			section.args = []any{viewer, ranks, size, 0}
		}
		rows, err := s.db.Query(r.Context(), section.query, section.args...)
		if err != nil {
			respond(w, 0, nil, err)
			return
		}
		items, err := storedb.CollectRows(rows, storedb.RowTo[json.RawMessage])
		if err != nil {
			respond(w, 0, nil, err)
			return
		}
		sections = append(sections, homeSection{section.key, section.title, section.kind, items})
	}
	httpx.JSON(w, 200, map[string]any{"sections": sections, "next_offset": next})
}
