package media

import (
	"context"
	"log/slog"
	"time"

	storedb "musicapp/internal/platform/mysqlstore"
	"musicapp/internal/platform/queue"
	"musicapp/internal/platform/storage"
)

type Cleanup struct {
	Queue                        *queue.Client
	DB                           *storedb.Pool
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
	if c.Queue != nil {
		if err := c.recoverJobs(ctx); err != nil {
			return err
		}
	}
	// Start a fresh retry window for legacy failures with no recorded terminal time.
	if _, err := c.DB.Exec(ctx, `UPDATE uploads u JOIN tracks t ON t.id=u.track_id SET u.failed_at=now(6)
 WHERE t.id=u.track_id AND t.status='failed' AND t.removed_at IS NULL
 AND u.failed_at IS NULL AND u.cleaned_at IS NULL AND `+noActiveJob); err != nil {
		return err
	}
	// Soft removal and manual retry compete for the same track row. Once removed,
	// no registration or retry can restart processing while storage is being cleared.
	if _, err := c.DB.Exec(ctx, `UPDATE tracks t JOIN uploads u ON u.track_id=t.id SET t.removed_at=now(6),t.visibility='private',t.published_at=NULL WHERE u.track_id=t.id AND u.cleaned_at IS NULL AND t.removed_at IS NULL
 AND t.status='failed' AND u.failed_at<=now(6)-INTERVAL 24 hour AND `+noActiveJob); err != nil {
		return err
	}
	rows, err := c.DB.Query(ctx, `SELECT d.id,d.object_key,d.track_id FROM discarded_uploads d
 LEFT JOIN tracks t ON t.id=d.track_id WHERE d.track_id IS NULL OR `+noActiveJob+`
 ORDER BY d.expires_at LIMIT 100`)
	if err != nil {
		return err
	}
	type item struct {
		ID, Key string
		Track   *int64
	}
	batch, err := storedb.CollectRows(rows, storedb.RowToStructByPos[item])
	if err != nil {
		return err
	}
	for _, it := range batch {
		if it.Track == nil {
			// Prevent the bulk importer from renewing an expired ticket during deletion.
			tag, err := c.DB.Exec(ctx, `UPDATE uploads SET cancelled_at=coalesce(cancelled_at,now(6))
 WHERE id=$1 AND object_key=$2 AND track_id IS NULL AND cleaned_at IS NULL
 AND expires_at<now(6)-INTERVAL 1 hour`, it.ID, it.Key)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				continue
			}
		}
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
		if _, err := c.DB.Exec(ctx, "UPDATE uploads SET cleaned_at=now(6) WHERE id=$1 AND object_key=$2 AND cleaned_at IS NULL", it.ID, it.Key); err != nil {
			return err
		}
	}
	// Keep catalog and listening history for previously playable songs.
	_, err = c.DB.Exec(ctx, `DELETE u FROM uploads u LEFT JOIN tracks t ON t.id=u.track_id WHERE u.cleaned_at<now(6)-INTERVAL 30 DAY AND (u.track_id IS NULL OR t.removed_at IS NOT NULL)`)
	return err
}

// Expired leases recover running jobs. Repair missing jobs separately, at most once
// per processing cycle, so a broken input cannot cause an infinite loop.
func (c Cleanup) recoverJobs(ctx context.Context) error {
	tx, err := c.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	rows, err := tx.Query(ctx, `SELECT t.id,u.recovered_at IS NOT NULL FROM tracks t
 JOIN uploads u ON u.track_id=t.id WHERE t.status IN ('uploaded','processing')
 AND t.removed_at IS NULL AND u.cleaned_at IS NULL AND t.updated_at<now(6)-INTERVAL 20 minute
 AND `+noActiveJob+` ORDER BY t.updated_at LIMIT 100 FOR UPDATE SKIP LOCKED`)
	if err != nil {
		return err
	}
	type orphan struct {
		ID        int64
		Recovered bool
	}
	jobs, err := storedb.CollectRows(rows, storedb.RowToStructByPos[orphan])
	if err != nil {
		return err
	}
	for _, job := range jobs {
		if job.Recovered {
			_, err = tx.Exec(ctx, `UPDATE tracks t JOIN uploads u ON u.track_id=t.id SET t.status='failed',u.failed_at=now(6) WHERE t.id=$1`, job.ID)
			if err != nil {
				return err
			}
			continue
		}
		if _, err = tx.Exec(ctx, `UPDATE tracks t JOIN uploads u ON u.track_id=t.id SET t.status='uploaded',u.recovered_at=now(6),u.failed_at=NULL WHERE t.id=$1`, job.ID); err != nil {
			return err
		}
		if err = enqueue(ctx, tx, c.Queue, job.ID); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}
