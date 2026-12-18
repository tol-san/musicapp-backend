package media

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"musicapp/internal/catalog"
	"musicapp/internal/platform/storage"
)

const (
	MaxUploadBytes = 200 << 20 // 200 MB
	uploadTTL      = 15 * time.Minute
)

var (
	ErrBadType  = errors.New("unsupported audio type")
	ErrBadSize  = errors.New("invalid file size")
	ErrTicket   = errors.New("upload not found or expired")
	ErrCreator  = errors.New("create an artist profile first")
	ErrQuota    = errors.New("upload quota exceeded")
	ErrNoObject = errors.New("uploaded file not found")
	ErrBadRef   = errors.New("artist or album not found")
	ErrMetadata = errors.New("invalid metadata or missing rights confirmation")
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
	catalog         *catalog.Service
	originalsBucket string
	db              *pgxpool.Pool
	queue           *river.Client[pgx.Tx]
}

func NewService(store *storage.Client, originalsBucket string, db *pgxpool.Pool, queue *river.Client[pgx.Tx]) *Service {
	return &Service{catalog: catalog.New(db), store: store, originalsBucket: originalsBucket, db: db, queue: queue}
}

type UploadTicket struct {
	ID        string            `json:"upload_id"`
	URL       string            `json:"upload_url"`
	Method    string            `json:"method"`
	Headers   map[string]string `json:"headers"`
	ExpiresIn int               `json:"expires_in"`
}

func (s *Service) CreateUpload(ctx context.Context, uid int64, contentType string, size int64) (UploadTicket, error) {
	contentType = strings.ToLower(strings.TrimSpace(contentType))
	ext, ok := allowedTypes[contentType]
	if !ok {
		return UploadTicket{}, ErrBadType
	}
	if size <= 0 || size > MaxUploadBytes {
		return UploadTicket{}, ErrBadSize
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return UploadTicket{}, err
	}
	defer tx.Rollback(ctx)
	// Serialize reservations per creator. Pending tickets count even before the PUT.
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", uid); err != nil {
		return UploadTicket{}, err
	}
	if _, err = catalog.Creator(ctx, tx, uid); errors.Is(err, pgx.ErrNoRows) {
		return UploadTicket{}, ErrCreator
	} else if err != nil {
		return UploadTicket{}, err
	}
	var active, daily, used int64
	err = tx.QueryRow(ctx, `SELECT count(*) FILTER(WHERE track_id IS NULL AND expires_at>now()),
 count(*) FILTER(WHERE created_at>now()-interval '24 hours'),
 coalesce(sum(size_bytes) FILTER(WHERE cleaned_at IS NULL),0)
 FROM uploads WHERE user_id=$1`, uid).Scan(&active, &daily, &used)
	if err != nil {
		return UploadTicket{}, err
	}
	if active >= 2 || daily >= 10 || used+size > 1<<30 {
		return UploadTicket{}, ErrQuota
	}
	id := rand.Text()
	key := fmt.Sprintf("originals/%d/%s.%s", uid, id, ext)
	p, err := s.store.PresignPut(ctx, s.originalsBucket, key, contentType, size, uploadTTL)
	if err != nil {
		return UploadTicket{}, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO uploads(id,user_id,object_key,content_type,size_bytes,expires_at)
 VALUES($1,$2,$3,$4,$5,now()+interval '15 minutes')`, id, uid, key, contentType, size)
	if err != nil {
		return UploadTicket{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return UploadTicket{}, err
	}
	return UploadTicket{ID: id, URL: p.URL, Method: "PUT", Headers: p.Headers, ExpiresIn: int(uploadTTL.Seconds())}, nil
}

type CreateTrackInput struct {
	catalog.Metadata
	UploadID string `json:"upload_id"`
	Rights   bool   `json:"rights_confirmed"`
}

func (s *Service) CreateTrack(ctx context.Context, uid int64, in CreateTrackInput) (catalog.Track, error) {
	var empty catalog.Track
	in.Title = strings.TrimSpace(in.Title)
	if in.UploadID == "" || !in.Rights || in.Title == "" || len(in.Title) > 200 || len(in.Description) > 4000 ||
		(in.TrackNumber != nil && (*in.TrackNumber < 1 || *in.TrackNumber > 9999)) {
		return empty, ErrMetadata
	}
	var key string
	var expected int64
	var prior *int64
	err := s.db.QueryRow(ctx, `SELECT object_key,size_bytes,track_id FROM uploads WHERE id=$1 AND user_id=$2
 AND (track_id IS NOT NULL OR expires_at>now())`, in.UploadID, uid).Scan(&key, &expected, &prior)
	if errors.Is(err, pgx.ErrNoRows) {
		return empty, ErrTicket
	}
	if err != nil {
		return empty, err
	}
	if prior != nil {
		return s.catalog.Track(ctx, uid, *prior)
	}
	size, err := s.store.Head(ctx, s.originalsBucket, key)
	if storage.IsNotFound(err) {
		return empty, ErrNoObject
	}
	if err != nil {
		return empty, err
	}
	if size != expected {
		return empty, ErrBadSize
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return empty, err
	}
	defer tx.Rollback(ctx)
	// Recheck expiry under lock after object storage I/O. Retries return the original track.
	err = tx.QueryRow(ctx, `SELECT track_id FROM uploads WHERE id=$1 AND user_id=$2 AND
 (track_id IS NOT NULL OR expires_at>clock_timestamp()) FOR UPDATE`, in.UploadID, uid).Scan(&prior)
	if errors.Is(err, pgx.ErrNoRows) {
		return empty, ErrTicket
	}
	if err != nil {
		return empty, err
	}
	if prior != nil {
		if err := tx.Rollback(ctx); err != nil {
			return empty, err
		}
		return s.catalog.Track(ctx, uid, *prior)
	}
	t, err := catalog.Register(ctx, tx, uid, key, in.Metadata)
	if errors.Is(err, pgx.ErrNoRows) {
		return empty, ErrBadRef
	}
	if err != nil {
		return empty, err
	}
	if _, err = tx.Exec(ctx, "UPDATE uploads SET track_id=$1 WHERE id=$2", t.ID, in.UploadID); err != nil {
		return empty, err
	}
	if _, err = s.queue.InsertTx(ctx, tx, TranscodeTrackArgs{TrackID: t.ID}, nil); err != nil {
		return empty, err
	}
	return t, tx.Commit(ctx)
}
