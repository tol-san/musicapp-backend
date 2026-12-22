// Package catalog owns artist, album and track records.
package catalog

import (
	"context"
	"errors"
	"time"

	"musicapp/internal/platform/cache"
	storedb "musicapp/internal/platform/mysqlstore"
)

type Service struct {
	db       *storedb.Pool
	cache    *cache.Store
	art      *ArtworkStore
	rankings rankingCache
}

func New(db *storedb.Pool) *Service { return &Service{db: db} }

type Track struct {
	ID          int64      `json:"id"`
	Title       string     `json:"title"`
	Description string     `json:"description"`
	AlbumID     *int64     `json:"album_id"`
	TrackNumber *int       `json:"track_number"`
	Status      string     `json:"status"`
	Visibility  string     `json:"visibility"`
	Duration    *int       `json:"duration_sec"`
	Published   *time.Time `json:"published_at"`
	Created     time.Time  `json:"created_at"`
}

const fields = "id,title,description,album_id,track_number,status,visibility,duration_sec,published_at,created_at"

func scanTrack(row storedb.Row) (t Track, err error) {
	err = row.Scan(&t.ID, &t.Title, &t.Description, &t.AlbumID, &t.TrackNumber, &t.Status, &t.Visibility, &t.Duration, &t.Published, &t.Created)
	return
}

type Metadata struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	AlbumID     *int64 `json:"album_id"`
	TrackNumber *int   `json:"track_number"`
}

func Creator(ctx context.Context, tx storedb.Tx, uid int64) (int64, error) {
	var id int64
	err := tx.QueryRow(ctx, "SELECT id FROM artists WHERE owner_id=$1", uid).Scan(&id)
	return id, err
}

// Register runs in the upload transaction so a track cannot exist without its job.
func Register(ctx context.Context, tx storedb.Tx, uid int64, key string, m Metadata) (Track, error) {
	artist, err := Creator(ctx, tx, uid)
	if err != nil {
		return Track{}, err
	}
	t, err := scanTrack(tx.WriteRow(ctx, `INSERT INTO tracks(owner_id,title,description,album_id,track_number,original_key,rights_confirmed_at)
 SELECT $1,$2,$3,$4,$5,$6,now(6)
 WHERE $4 IS NULL OR EXISTS(SELECT 1 FROM albums WHERE id=$4 AND artist_id=$7)
`, `SELECT `+fields+` FROM tracks WHERE id=LAST_INSERT_ID()`, uid, m.Title, m.Description, m.AlbumID, m.TrackNumber, key, artist))
	if err != nil {
		return Track{}, err
	}
	_, err = tx.Exec(ctx, "INSERT INTO track_artists(track_id,artist_id,role) VALUES($1,$2,'main')", t.ID, artist)
	return t, err
}

func (s *Service) Track(ctx context.Context, uid, id int64) (Track, error) {
	return scanTrack(s.db.QueryRow(ctx, `SELECT `+fields+` FROM tracks WHERE id=$1 AND removed_at IS NULL
 AND (owner_id=$2 OR id IN (SELECT id FROM published_tracks))`, id, uid))
}

func (s *Service) BeginProcessing(ctx context.Context, id int64) (string, error) {
	var key string
	err := s.db.WriteRow(ctx, `UPDATE tracks SET status='processing' WHERE id=$1 AND removed_at IS NULL
 AND status <> 'ready'`, `SELECT original_key FROM tracks WHERE id=$1`, id).Scan(&key)
	if errors.Is(err, storedb.ErrNoRows) {
		return "", nil
	}
	return key, err
}

func (s *Service) Failed(ctx context.Context, id int64) error {
	_, err := s.db.Exec(ctx, `UPDATE tracks t JOIN uploads u ON u.track_id=t.id SET t.status='failed',u.failed_at=now(6) WHERE t.id=$1 AND t.status='processing' AND t.removed_at IS NULL`, id)
	return err
}

func (s *Service) Ready(ctx context.Context, id int64, duration int, key string) error {
	_, err := s.db.Exec(ctx, `UPDATE tracks SET status='ready',duration_sec=$2,hls_manifest_key=$3 WHERE id=$1 AND removed_at IS NULL`, id, duration, key)
	return err
}
