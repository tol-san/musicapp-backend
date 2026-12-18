// Command import-mp3 runs inside a one-off admin container, never as an HTTP route.
package main

import (
	"archive/tar"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"musicapp/internal/catalog"
	"musicapp/internal/media"
	"musicapp/internal/platform/config"
	"musicapp/internal/platform/storage"
)

func main() {
	public := len(os.Args) == 4 && os.Args[3] == "--public"
	if (!public && len(os.Args) != 3) || os.Args[2] != "--confirm-rights" {
		log.Fatal("usage: import-mp3 CREATOR_USERNAME --confirm-rights [--public]")
	}
	if err := run(context.Background(), os.Args[1], os.Stdin, public); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, username string, input io.Reader, public bool) error {
	cfg := config.Load()
	db, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer db.Close()
	var uid int64
	err = db.QueryRow(ctx, "SELECT owner_id FROM artists WHERE username=$1 AND owner_id IS NOT NULL", username).Scan(&uid)
	if err != nil {
		return fmt.Errorf("cannot resolve creator @%s: %w", username, err)
	}
	store, err := storage.New(ctx, storage.Config{Endpoint: cfg.R2Endpoint, AccessKey: cfg.R2AccessKey, SecretKey: cfg.R2SecretKey, Region: cfg.R2Region})
	if err != nil {
		return err
	}
	q, err := river.NewClient(riverpgxv5.New(db), &river.Config{})
	if err != nil {
		return err
	}
	service := media.NewService(store, cfg.OriginalsBucket, db, q)
	tr := tar.NewReader(input)
	var ids []int64
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		title := strings.TrimSpace(strings.TrimSuffix(h.Name, ".mp3"))
		if h.Typeflag != tar.TypeReg || path.Base(h.Name) != h.Name || !strings.HasSuffix(h.Name, ".mp3") || !utf8.ValidString(title) || len(title) == 0 || len(title) > 200 || h.Size <= 0 || h.Size > media.MaxUploadBytes {
			return fmt.Errorf("invalid MP3 entry %q", h.Name)
		}
		data, err := io.ReadAll(tr)
		if err != nil {
			return err
		}
		// Reuse registrations on retries, including after a lost SSH connection.
		id := fmt.Sprintf("import-%d-%x", uid, sha256.Sum256(data))
		key := fmt.Sprintf("originals/%d/%s.mp3", uid, rand.Text())
		var registered bool
		err = db.QueryRow(ctx, `INSERT INTO uploads(id,user_id,object_key,content_type,size_bytes,expires_at)
 VALUES($1,$2,$3,'audio/mpeg',$4,now()+interval '15 minutes')
 ON CONFLICT(id) DO UPDATE SET
 object_key=CASE WHEN uploads.track_id IS NULL AND uploads.cleaned_at IS NOT NULL THEN excluded.object_key ELSE uploads.object_key END,
 cleaned_at=CASE WHEN uploads.track_id IS NULL THEN NULL ELSE uploads.cleaned_at END,
 expires_at=CASE WHEN uploads.track_id IS NULL THEN excluded.expires_at ELSE uploads.expires_at END
 WHERE uploads.user_id=excluded.user_id
 RETURNING object_key,track_id IS NOT NULL`, id, uid, key, h.Size).Scan(&key, &registered)
		if err != nil {
			return err
		}
		if !registered {
			if err := store.Upload(ctx, cfg.OriginalsBucket, key, "audio/mpeg", data); err != nil {
				return err
			}
		}
		track, err := service.CreateTrack(ctx, uid, media.CreateTrackInput{Metadata: catalog.Metadata{Title: title}, UploadID: id, Rights: true})
		if err != nil {
			return fmt.Errorf("%s: %w", title, err)
		}
		ids = append(ids, track.ID)
		fmt.Printf("[%d] @%s | %s | track %d (%s)\n", len(ids), username, title, track.ID, track.Status)
	}
	if len(ids) == 0 {
		return errors.New("no MP3 files received")
	}
	if public {
		return publishBatch(ctx, db, uid, ids)
	}
	fmt.Printf("Registered or resumed %d tracks. New tracks are private.\n", len(ids))
	return nil
}

// Publish only tracks from this invocation. The worker may still be transcoding
// them when the last file arrives. Re-running after interruption is safe.
func publishBatch(ctx context.Context, db *pgxpool.Pool, uid int64, ids []int64) error {
	ctx, cancel := context.WithTimeout(ctx, time.Hour)
	defer cancel()
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	var failed []int64
	published := 0
	for len(ids) > 0 {
		_, err := db.Exec(ctx, `UPDATE tracks SET visibility='public',published_at=coalesce(published_at,now())
  WHERE owner_id=$1 AND id=ANY($2::bigint[]) AND removed_at IS NULL
  AND rights_confirmed_at IS NOT NULL AND status='ready'
  AND (visibility<>'public' OR published_at IS NULL)`, uid, ids)
		if err != nil {
			return err
		}
		var pending, blocked []int64
		var ready int
		err = db.QueryRow(ctx, `WITH batch AS (
  SELECT DISTINCT input.id, CASE
   WHEN t.id IS NULL OR t.removed_at IS NOT NULL OR t.rights_confirmed_at IS NULL OR t.status='failed' THEN 'blocked'
   WHEN t.status='ready' AND t.visibility='public' AND t.published_at IS NOT NULL THEN 'published'
   ELSE 'waiting' END AS state
  FROM unnest($2::bigint[]) input(id) LEFT JOIN tracks t ON t.id=input.id AND t.owner_id=$1
  ) SELECT count(*) FILTER(WHERE state='published'),
   array_agg(id) FILTER(WHERE state='waiting'),array_agg(id) FILTER(WHERE state='blocked') FROM batch`, uid, ids).Scan(&ready, &pending, &blocked)
		if err != nil {
			return err
		}
		failed = append(failed, blocked...)
		published += ready
		ids = pending
		fmt.Printf("Public: %d | Processing: %d | Failed or unavailable: %d\n", published, len(ids), len(failed))
		if len(ids) > 0 {
			select {
			case <-ctx.Done():
				return fmt.Errorf("processing timeout, rerun to finish publishing tracks %v", ids)
			case <-ticker.C:
			}
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("could not publish track IDs %v", failed)
	}
	return nil
}
