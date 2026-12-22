// Package queue leases transcode jobs in MySQL. The insert shares the track
// transaction. A crashed worker's lease expires after the FFmpeg deadline.
package queue

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	db "musicapp/internal/platform/mysqlstore"
)

const MaxAttempts = 5

var ErrPermanent = errors.New("permanent transcode failure")

type Worker interface {
	Work(context.Context, int64, int) error
}
type Client struct {
	pool   *db.Pool
	worker Worker
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

func New(ctx context.Context, p *db.Pool, w Worker) (*Client, error) {
	if err := p.QueryRow(ctx, "SELECT COUNT(*) FROM transcode_jobs").Scan(new(int64)); err != nil {
		return nil, err
	}
	return &Client{pool: p, worker: w}, nil
}
func NewInsertOnly(ctx context.Context, p *db.Pool) (*Client, error) { return New(ctx, p, nil) }
func (c *Client) InsertTx(ctx context.Context, tx db.Tx, id int64) error {
	_, err := tx.Exec(ctx, "INSERT INTO transcode_jobs(track_id) VALUES($1)", id)
	return err
}
func (c *Client) Start(ctx context.Context) error {
	if c.worker == nil || c.cancel != nil {
		return errors.New("invalid queue worker")
	}
	ctx, c.cancel = context.WithCancel(ctx)
	for range 2 {
		c.wg.Go(func() {
			for ctx.Err() == nil {
				err := c.run(ctx)
				if err == nil {
					continue
				}
				if !errors.Is(err, db.ErrNoRows) && ctx.Err() == nil {
					slog.Error("transcode queue", "err", err)
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(time.Second):
				}
			}
		})
	}
	return nil
}
func (c *Client) Stop(context.Context) error { c.cancel(); c.wg.Wait(); return nil }
func (c *Client) run(ctx context.Context) error {
	var id int64
	var attempt int
	err := db.BeginFunc(ctx, c.pool, func(tx db.Tx) error {
		if e := tx.QueryRow(ctx, "SELECT track_id,attempts FROM transcode_jobs WHERE available_at<=NOW(6) ORDER BY available_at LIMIT 1 FOR UPDATE SKIP LOCKED").Scan(&id, &attempt); e != nil {
			return e
		}
		attempt++
		_, e := tx.Exec(ctx, "UPDATE transcode_jobs SET attempts=$2,available_at=NOW(6)+INTERVAL 20 MINUTE WHERE track_id=$1", id, attempt)
		return e
	})
	if err != nil {
		return err
	}
	work, cancel := context.WithTimeout(ctx, 15*time.Minute)
	err = c.worker.Work(work, id, attempt)
	cancel()
	finish, done := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer done()
	if err == nil || errors.Is(err, ErrPermanent) || attempt >= MaxAttempts {
		_, e := c.pool.Exec(finish, "DELETE FROM transcode_jobs WHERE track_id=$1 AND attempts=$2", id, attempt)
		if e != nil {
			return e
		}
	} else {
		_, e := c.pool.Exec(finish, "UPDATE transcode_jobs SET available_at=NOW(6)+INTERVAL $3 SECOND WHERE track_id=$1 AND attempts=$2", id, attempt, attempt*attempt)
		if e != nil {
			return e
		}
	}
	return err
}
