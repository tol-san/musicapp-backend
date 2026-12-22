package search

import (
	"context"
	"encoding/json"
	"strings"

	"musicapp/internal/auth"
	storedb "musicapp/internal/platform/mysqlstore"
	"musicapp/internal/trackinfo"
)

// Service ranks catalog matches with optional Meilisearch and hydrates them from MySQL.
type Service struct {
	db    *storedb.Pool
	meili *meili
}

// NewService creates a new search Service backed by db.
func NewService(db *storedb.Pool) *Service { return &Service{db: db} }

type ArtistHit struct {
	ID       int64   `json:"id"`
	Name     string  `json:"name"`
	ImageURL *string `json:"image_url"`
}

type AlbumHit struct {
	ID       int64   `json:"id"`
	Title    string  `json:"title"`
	Artist   string  `json:"artist"`
	CoverURL *string `json:"cover_url"`
}

type Results struct {
	Tracks  []json.RawMessage `json:"tracks"`
	Artists []ArtistHit       `json:"artists"`
	Albums  []AlbumHit        `json:"albums"`
}

// escapeLike makes user input safe inside an ILIKE pattern.
func escapeLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

// Search queries ready tracks, artists, and albums matching q, returning up to limit hits per category.
func (s *Service) Search(ctx context.Context, q string, limit int) (Results, error) {
	if s.meili != nil && s.meili.ready.Load() {
		if ids, err := s.meili.lookup(ctx, q, limit); err == nil {
			return s.ranked(ctx, ids)
		}
	}
	like := "%" + escapeLike(q) + "%"
	res := Results{Tracks: []json.RawMessage{}, Artists: []ArtistHit{}, Albums: []AlbumHit{}}

	// ---- tracks (title or any artist name) ----
	rows, err := s.db.Query(ctx, `
		SELECT `+trackinfo.Card+`
        FROM published_tracks t
		WHERE (
		  t.title COLLATE utf8mb4_0900_as_ci LIKE $3 OR EXISTS (
		    SELECT 1 FROM track_artists ta JOIN artists a ON a.id = ta.artist_id
		    WHERE ta.track_id = t.id AND (a.name COLLATE utf8mb4_0900_as_ci LIKE $3)))
		ORDER BY GREATEST(
		  (LOCATE(LOWER($2),LOWER(t.title))=1),
		  COALESCE((SELECT max((LOCATE(LOWER($2),LOWER(a.name))=1))
		            FROM track_artists ta JOIN artists a ON a.id = ta.artist_id
		            WHERE ta.track_id = t.id), 0)) DESC, t.id DESC
		LIMIT $4`, auth.UserFrom(ctx).ID, q, like, limit)
	if err != nil {
		return res, err
	}
	res.Tracks, err = storedb.CollectRows(rows, storedb.RowTo[json.RawMessage])
	if err != nil {
		return res, err
	}

	// ---- artists ----
	ar, err := s.db.Query(ctx, `
		SELECT id, name, image_url FROM artists
		WHERE name COLLATE utf8mb4_0900_as_ci LIKE $2
		ORDER BY (LOCATE(LOWER($1),LOWER(name))=1) DESC, id LIMIT $3`, q, like, limit)
	if err != nil {
		return res, err
	}
	res.Artists, err = storedb.CollectRows(ar, storedb.RowToStructByPos[ArtistHit])
	if err != nil {
		return res, err
	}

	// ---- albums ----
	al, err := s.db.Query(ctx, `
		SELECT al.id, al.title, ar.name, al.cover_url
		FROM albums al JOIN artists ar ON ar.id = al.artist_id
		WHERE `+albumVisibility+` AND al.title COLLATE utf8mb4_0900_as_ci LIKE $2
		ORDER BY (LOCATE(LOWER($1),LOWER(al.title))=1) DESC, al.id LIMIT $3`, q, like, limit)
	if err != nil {
		return res, err
	}
	res.Albums, err = storedb.CollectRows(al, storedb.RowToStructByPos[AlbumHit])
	return res, err
}

// Recheck visibility and hydrate personalized cards from MySQL in hit order.
func (s *Service) ranked(ctx context.Context, ids [3][]int64) (Results, error) {
	const hits = ` JSON_TABLE($2, '$[*]' COLUMNS (pos FOR ORDINALITY, id BIGINT PATH '$')) AS hits `
	var res Results
	user := auth.UserFrom(ctx).ID
	rows, err := s.db.Query(ctx, "SELECT "+trackinfo.Card+" FROM "+hits+" JOIN published_tracks t ON t.id=hits.id ORDER BY hits.pos", user, ids[0])
	if err != nil {
		return res, err
	}
	res.Tracks, err = storedb.CollectRows(rows, storedb.RowTo[json.RawMessage])
	if err != nil {
		return res, err
	}
	rows, err = s.db.Query(ctx, "SELECT a.id,a.name,a.image_url FROM "+hits+" JOIN artists a ON a.id=hits.id ORDER BY hits.pos", user, ids[1])
	if err != nil {
		return res, err
	}
	res.Artists, err = storedb.CollectRows(rows, storedb.RowToStructByPos[ArtistHit])
	if err != nil {
		return res, err
	}
	rows, err = s.db.Query(ctx, "SELECT al.id,al.title,ar.name,al.cover_url FROM "+hits+" JOIN albums al ON al.id=hits.id JOIN artists ar ON ar.id=al.artist_id WHERE "+albumVisibility+" ORDER BY hits.pos", user, ids[2])
	if err != nil {
		return res, err
	}
	res.Albums, err = storedb.CollectRows(rows, storedb.RowToStructByPos[AlbumHit])
	return res, err
}
