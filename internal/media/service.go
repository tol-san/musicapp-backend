package media

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"time"

	"musicapp/internal/catalog"
	storedb "musicapp/internal/platform/mysqlstore"
	"musicapp/internal/platform/queue"
	"musicapp/internal/platform/storage"
)

const (
	MaxUploadBytes = 200 << 20 // 200 MiB
	uploadTTL      = 15 * time.Minute
)

var (
	ErrRetry    = errors.New("track is not available for retry")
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
	db              *storedb.Pool
	queue           *queue.Client
}

func NewService(store *storage.Client, originalsBucket string, db *storedb.Pool, queue *queue.Client) *Service {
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
	if _, err = tx.Exec(ctx, "SELECT id FROM users WHERE id=$1 FOR UPDATE", uid); err != nil {
		return UploadTicket{}, err
	}
	if _, err = catalog.Creator(ctx, tx, uid); errors.Is(err, storedb.ErrNoRows) {
		return UploadTicket{}, ErrCreator
	} else if err != nil {
		return UploadTicket{}, err
	}
	var active, daily, used int64
	err = tx.QueryRow(ctx, `SELECT count(CASE WHEN track_id IS NULL AND cancelled_at IS NULL AND expires_at>now(6) THEN 1 END),
 count(CASE WHEN created_at>now(6)-INTERVAL 24 hour THEN 1 END),
 coalesce(sum(IF(cleaned_at IS NULL,size_bytes,0)),0)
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
 VALUES($1,$2,$3,$4,$5,now(6)+INTERVAL 15 minute)`, id, uid, key, contentType, size)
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
	err := s.db.QueryRow(ctx, `SELECT object_key,size_bytes,track_id FROM uploads WHERE id=$1 AND user_id=$2 AND cancelled_at IS NULL AND cleaned_at IS NULL
 AND (track_id IS NOT NULL OR expires_at>now(6))`, in.UploadID, uid).Scan(&key, &expected, &prior)
	if errors.Is(err, storedb.ErrNoRows) {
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
	err = tx.QueryRow(ctx, `SELECT track_id FROM uploads WHERE id=$1 AND user_id=$2 AND cancelled_at IS NULL AND cleaned_at IS NULL AND
 (track_id IS NOT NULL OR expires_at>now(6)) FOR UPDATE`, in.UploadID, uid).Scan(&prior)
	if errors.Is(err, storedb.ErrNoRows) {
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
	if errors.Is(err, storedb.ErrNoRows) {
		return empty, ErrBadRef
	}
	if err != nil {
		return empty, err
	}
	if _, err = tx.Exec(ctx, "UPDATE uploads SET track_id=$1 WHERE id=$2", t.ID, in.UploadID); err != nil {
		return empty, err
	}
	if err = enqueue(ctx, tx, s.queue, t.ID); err != nil {
		return empty, err
	}
	return t, tx.Commit(ctx)
}

// A cancelled ticket can never register a track, even if its signed PUT completes later.
func (s *Service) CancelUpload(ctx context.Context, uid int64, id string) error {
	tag, err := s.db.Exec(ctx, `UPDATE uploads SET cancelled_at=coalesce(cancelled_at,now(6))
 WHERE id=$1 AND user_id=$2 AND track_id IS NULL`, id, uid)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrTicket
	}
	return nil
}

// Include scheduled retries and jobs created before the lifecycle migration.
const noActiveJob = `NOT EXISTS (SELECT 1 FROM transcode_jobs j WHERE j.track_id=t.id)`

func enqueue(ctx context.Context, tx storedb.Tx, q *queue.Client, id int64) error {
	err := q.InsertTx(ctx, tx, id)
	return err
}

func (s *Service) RetryTrack(ctx context.Context, uid, id int64) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var failed bool
	err = tx.QueryRow(ctx, `SELECT t.status='failed' AND `+noActiveJob+`
 FROM tracks t JOIN uploads u ON u.track_id=t.id
 WHERE t.id=$1 AND t.owner_id=$2 AND u.user_id=$2 AND t.removed_at IS NULL
 AND u.cleaned_at IS NULL AND u.cancelled_at IS NULL FOR UPDATE`, id, uid).Scan(&failed)
	if err != nil {
		return err
	}
	if !failed {
		return ErrRetry
	}
	if _, err = tx.Exec(ctx, `UPDATE tracks SET status='uploaded' WHERE id=$1`, id); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `UPDATE uploads SET failed_at=NULL,recovered_at=NULL WHERE track_id=$1`, id); err != nil {
		return err
	}
	if err = enqueue(ctx, tx, s.queue, id); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
