package search

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"musicapp/internal/auth"
	"musicapp/internal/trackinfo"
)

// Service executes catalog searches against PostgreSQL using pg_trgm similarity and ILIKE.
type Service struct{ db *pgxpool.Pool }

// NewService creates a new search Service backed by db.
func NewService(db *pgxpool.Pool) *Service { return &Service{db: db} }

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
	like := "%" + escapeLike(q) + "%"
	res := Results{Tracks: []json.RawMessage{}, Artists: []ArtistHit{}, Albums: []AlbumHit{}}

	// ---- tracks (title or any artist name) ----
	rows, err := s.db.Query(ctx, `
		SELECT `+trackinfo.Card+`
        FROM published_tracks t
		WHERE (
		  t.title ILIKE $3 OR t.title % $2 OR EXISTS (
		    SELECT 1 FROM track_artists ta JOIN artists a ON a.id = ta.artist_id
		    WHERE ta.track_id = t.id AND (a.name ILIKE $3 OR a.name % $2)))
		ORDER BY GREATEST(
		  similarity(t.title, $2),
		  COALESCE((SELECT max(similarity(a.name, $2))
		            FROM track_artists ta JOIN artists a ON a.id = ta.artist_id
		            WHERE ta.track_id = t.id), 0)) DESC, t.id DESC
		LIMIT $4`, auth.UserFrom(ctx).ID, q, like, limit)
	if err != nil {
		return res, err
	}
	res.Tracks, err = pgx.CollectRows(rows, pgx.RowTo[json.RawMessage])
	if err != nil {
		return res, err
	}

	// ---- artists ----
	ar, err := s.db.Query(ctx, `
		SELECT id, name, image_url FROM artists
		WHERE name ILIKE $2 OR name % $1
		ORDER BY similarity(name, $1) DESC, id LIMIT $3`, q, like, limit)
	if err != nil {
		return res, err
	}
	defer ar.Close()
	for ar.Next() {
		var h ArtistHit
		if err := ar.Scan(&h.ID, &h.Name, &h.ImageURL); err != nil {
			return res, err
		}
		res.Artists = append(res.Artists, h)
	}
	if err := ar.Err(); err != nil {
		return res, err
	}

	// ---- albums ----
	al, err := s.db.Query(ctx, `
		SELECT al.id, al.title, ar.name, al.cover_url
		FROM albums al JOIN artists ar ON ar.id = al.artist_id
		WHERE (al.title ILIKE $2 OR al.title % $1) AND (ar.owner_id IS NULL OR EXISTS (SELECT FROM published_tracks WHERE album_id=al.id))
		ORDER BY similarity(al.title, $1) DESC, al.id LIMIT $3`, q, like, limit)
	if err != nil {
		return res, err
	}
	defer al.Close()
	for al.Next() {
		var h AlbumHit
		if err := al.Scan(&h.ID, &h.Title, &h.Artist, &h.CoverURL); err != nil {
			return res, err
		}
		res.Albums = append(res.Albums, h)
	}
	return res, al.Err()
}
