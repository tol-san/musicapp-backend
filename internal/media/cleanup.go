package media

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"musicapp/internal/platform/storage"
)

type Cleanup struct {
	DB                           *pgxpool.Pool
	Store                        *storage.Client
	OriginalsBucket, MediaBucket string
}

// Wait past ticket validity and the maximum transcode runtime before deleting.
// All deletes are idempotent, including across multiple worker processes.
func (c Cleanup) Run(ctx context.Context) {
	ticker := time.NewTicker(15 * time.Minute)
	defer ticker.Stop()
	for {
		if err := c.sweep(ctx); err != nil && ctx.Err() == nil {
			slog.Error("upload cleanup", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (c Cleanup) sweep(ctx context.Context) error {
	rows, err := c.DB.Query(ctx, `SELECT id,object_key,track_id FROM discarded_uploads ORDER BY expires_at LIMIT 100`)
	if err != nil {
		return err
	}
	type item struct {
		ID, Key string
		Track   *int64
	}
	batch, err := pgx.CollectRows(rows, pgx.RowToStructByPos[item])
	if err != nil {
		return err
	}
	for _, it := range batch {
		if err := c.Store.Delete(ctx, c.OriginalsBucket, it.Key); err != nil {
			slog.Error("delete original", "err", err)
			continue
		}
		if it.Track != nil {
			if err := c.Store.DeleteTrackMedia(ctx, c.MediaBucket, *it.Track); err != nil {
				slog.Error("delete HLS", "err", err)
				continue
			}
		}
		if _, err := c.DB.Exec(ctx, "UPDATE uploads SET cleaned_at=now() WHERE id=$1", it.ID); err != nil {
			return err
		}
	}
	return nil
}
