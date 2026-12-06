package media

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"musicapp/internal/platform/storage"
)

const (
	MaxUploadBytes  = 200 << 20 // 200 MB
	uploadTTL       = 15 * time.Minute
	OriginalsPrefix = "originals/"
)

var (
	ErrBadType  = errors.New("unsupported audio type")
	ErrBadSize  = errors.New("invalid file size")
	ErrBadKey   = errors.New("invalid key")
	ErrNoObject = errors.New("uploaded file not found")
	ErrBadRef   = errors.New("artist or album not found")
	ErrBadTitle = errors.New("title required")
)

// content-type -> extension
var allowedTypes = map[string]string{
	"audio/mpeg":   "mp3",
	"audio/mp3":    "mp3",
	"audio/wav":    "wav",
	"audio/x-wav":  "wav",
	"audio/flac":   "flac",
	"audio/x-flac": "flac",
	"audio/mp4":    "m4a",
	"audio/x-m4a":  "m4a",
	"audio/aac":    "aac",
	"audio/ogg":    "ogg",
}

type Service struct {
	store           *storage.Client
	originalsBucket string
	db              *pgxpool.Pool
	queue           *river.Client[pgx.Tx]
}

func NewService(store *storage.Client, originalsBucket string, db *pgxpool.Pool, queue *river.Client[pgx.Tx]) *Service {
	return &Service{store: store, originalsBucket: originalsBucket, db: db, queue: queue}
}

type UploadTicket struct {
	Key       string            `json:"key"`
	URL       string            `json:"upload_url"`
	Method    string            `json:"method"`
	Headers   map[string]string `json:"headers"`
	ExpiresIn int               `json:"expires_in"`
}

func (s *Service) CreateUpload(ctx context.Context, contentType string, size int64) (UploadTicket, error) {
	contentType = strings.ToLower(strings.TrimSpace(contentType))
	ext, ok := allowedTypes[contentType]
	if !ok {
		return UploadTicket{}, ErrBadType
	}
	if size <= 0 || size > MaxUploadBytes {
		return UploadTicket{}, ErrBadSize
	}

	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		return UploadTicket{}, err
	}
	now := time.Now().UTC()
	key := fmt.Sprintf("%s%04d/%02d/%s.%s",
		OriginalsPrefix, now.Year(), int(now.Month()), hex.EncodeToString(id), ext)

	p, err := s.store.PresignPut(ctx, s.originalsBucket, key, contentType, size, uploadTTL)
	if err != nil {
		return UploadTicket{}, err
	}

	return UploadTicket{
		Key:       key,
		URL:       p.URL,
		Method:    "PUT",
		Headers:   p.Headers,
		ExpiresIn: int(uploadTTL.Seconds()),
	}, nil
}

type Track struct {
	ID          int64     `json:"id"`
	Title       string    `json:"title"`
	AlbumID     *int64    `json:"album_id"`
	TrackNumber *int      `json:"track_number"`
	Status      string    `json:"status"`
	OriginalKey string    `json:"original_key"`
	CreatedAt   time.Time `json:"created_at"`
}

type CreateTrackInput struct {
	Key         string
	Title       string
	ArtistID    int64
	AlbumID     *int64
	TrackNumber *int
}

func (s *Service) CreateTrack(ctx context.Context, in CreateTrackInput) (Track, error) {
	in.Title = strings.TrimSpace(in.Title)
	if in.Title == "" {
		return Track{}, ErrBadTitle
	}
	if !strings.HasPrefix(in.Key, OriginalsPrefix) || strings.Contains(in.Key, "..") {
		return Track{}, ErrBadKey
	}

	size, err := s.store.Head(ctx, s.originalsBucket, in.Key)
	if err != nil {
		if storage.IsNotFound(err) {
			return Track{}, ErrNoObject
		}
		return Track{}, err
	}
	if size <= 0 || size > MaxUploadBytes {
		return Track{}, ErrBadSize
	}

	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Track{}, err
	}
	defer tx.Rollback(ctx)

	var ok bool
	if err := tx.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM artists WHERE id=$1)`, in.ArtistID).Scan(&ok); err != nil {
		return Track{}, err
	}
	if !ok {
		return Track{}, ErrBadRef
	}
	if in.AlbumID != nil {
		if err := tx.QueryRow(ctx,
			`SELECT EXISTS (SELECT 1 FROM albums WHERE id=$1)`, *in.AlbumID).Scan(&ok); err != nil {
			return Track{}, err
		}
		if !ok {
			return Track{}, ErrBadRef
		}
	}

	var t Track
	err = tx.QueryRow(ctx,
		`INSERT INTO tracks (album_id, title, track_number, status, original_key)
		 VALUES ($1, $2, $3, 'uploaded', $4)
		 RETURNING id, title, album_id, track_number, status, original_key, created_at`,
		in.AlbumID, in.Title, in.TrackNumber, in.Key,
	).Scan(&t.ID, &t.Title, &t.AlbumID, &t.TrackNumber, &t.Status, &t.OriginalKey, &t.CreatedAt)
	if err != nil {
		return Track{}, err
	}

	if _, err := tx.Exec(ctx,
		`INSERT INTO track_artists (track_id, artist_id, role) VALUES ($1, $2, 'main')`,
		t.ID, in.ArtistID); err != nil {
		return Track{}, err
	}

	if _, err := s.queue.InsertTx(ctx, tx, TranscodeTrackArgs{TrackID: t.ID}, nil); err != nil {
		return Track{}, err
	}

	if err := tx.Commit(ctx); err != nil {
		return Track{}, err
	}
	return t, nil
}
