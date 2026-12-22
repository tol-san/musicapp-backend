package catalog

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"musicapp/internal/platform/httpx"
	storedb "musicapp/internal/platform/mysqlstore"
	"musicapp/internal/trackinfo"
)

// Only queries against the base tracks table may use this expression.
const studioCard = `JSON_MERGE_PRESERVE(` + trackinfo.Card + `, CASE WHEN t.owner_id=$1
 THEN JSON_OBJECT('scheduled_at',DATE_FORMAT(t.scheduled_at,'%Y-%m-%dT%H:%i:%s.%fZ')) ELSE JSON_OBJECT() END)`

func (s *Service) releaseRoutes(r chi.Router) {
	r.Get("/me/albums/{id}", s.studioAlbum)
	r.Put("/albums/{id}/order", s.orderAlbum)
	r.Post("/albums/{id}/publish", s.release(true))
	r.Put("/albums/{id}/schedule", s.release(true))
	r.Delete("/albums/{id}/schedule", s.release(true))
	r.Put("/tracks/{id}/schedule", s.release(false))
	r.Delete("/tracks/{id}/schedule", s.release(false))
}

func (s *Service) studioAlbum(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	s.one(w, r, `SELECT JSON_OBJECT('id',al.id,'title',al.title,'release_date',al.release_date,
 'cover_url',al.cover_url,'tracks',coalesce((SELECT CAST(CONCAT('[',GROUP_CONCAT(`+studioCard+` ORDER BY t.track_number IS NULL,t.track_number,t.id),']') AS JSON)
 FROM tracks t WHERE t.album_id=al.id AND t.owner_id=$1 AND t.removed_at IS NULL),JSON_ARRAY()))
 FROM albums al JOIN artists a ON a.id=al.artist_id WHERE a.owner_id=$1 AND al.id=$2`, uid(r), id(r))
}

var (
	errOrder    = errors.New("provide every active album track exactly once")
	errChanged  = errors.New("Album tracks changed. Refresh the album and try again.")
	errSchedule = errors.New("release requires private, ready tracks with confirmed rights")
	errTime     = errors.New("scheduled_at must be a future RFC3339 timestamp")
)

// Lock the parent before reading its members. Concurrent registrations must
// acquire a foreign key lock on this album before they can become members.
func lockAlbum(ctx context.Context, tx storedb.Tx, owner, album int64) error {
	var n int64
	return tx.QueryRow(ctx, `SELECT al.id FROM albums al JOIN artists a ON a.id=al.artist_id
 WHERE al.id=$1 AND a.owner_id=$2 FOR UPDATE`, album, owner).Scan(&n)
}

func (s *Service) orderAlbum(w http.ResponseWriter, r *http.Request) {
	var in struct {
		IDs []int64 `json:"track_ids"`
	}
	if !decodePatch(r, &in) || len(in.IDs) == 0 || len(in.IDs) > 9999 {
		httpx.Error(w, 400, errOrder.Error())
		return
	}
	seen := make(map[int64]bool, len(in.IDs))
	for _, v := range in.IDs {
		if v <= 0 || seen[v] {
			httpx.Error(w, 400, errOrder.Error())
			return
		}
		seen[v] = true
	}
	ctx, owner, album := r.Context(), uid(r), id(r)
	err := storedb.BeginFunc(ctx, s.db, func(tx storedb.Tx) error {
		if err := lockAlbum(ctx, tx, owner, album); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT id FROM tracks WHERE owner_id=$1 AND album_id=$2
    AND removed_at IS NULL ORDER BY id FOR UPDATE`, owner, album)
		if err != nil {
			return err
		}
		ids, err := storedb.CollectRows(rows, storedb.RowTo[int64])
		if err != nil {
			return err
		}
		if len(ids) != len(in.IDs) {
			return errOrder
		}
		for _, v := range ids {
			if !seen[v] {
				return errOrder
			}
		}
		_, err = tx.Exec(ctx, `UPDATE tracks t JOIN JSON_TABLE($1,'$[*]' COLUMNS(id BIGINT PATH '$',pos FOR ORDINALITY)) o ON t.id=o.id SET t.track_number=o.pos`, in.IDs)
		return err
	})
	if errors.Is(err, errOrder) {
		httpx.Error(w, 409, err.Error())
		return
	}
	if err != nil {
		respond(w, 0, nil, err)
		return
	}
	s.invalidate(ctx)
	w.WriteHeader(http.StatusNoContent)
}

// Album publication or scheduling is a batch operation on the current private tracks.
// Already released singles keep their original publication timestamps.
func (s *Service) release(album bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		publish := r.Method == http.MethodPost
		var expected map[int64]bool
		if publish {
			var body struct {
				IDs []int64 `json:"track_ids"`
			}
			if !decodePatch(r, &body) || len(body.IDs) == 0 || len(body.IDs) > 9999 {
				httpx.Error(w, 400, "provide the private track IDs")
				return
			}
			expected = make(map[int64]bool, len(body.IDs))
			for _, id := range body.IDs {
				if id <= 0 || expected[id] {
					httpx.Error(w, 400, "invalid or duplicate private track ID")
					return
				}
				expected[id] = true
			}
		}
		var in struct {
			At *time.Time `json:"scheduled_at"`
		}
		if r.Method == http.MethodPut && (!decodePatch(r, &in) || in.At == nil || in.At.Year() < 1) {
			httpx.Error(w, 400, errTime.Error())
			return
		}
		ctx, owner, target := r.Context(), uid(r), id(r)
		err := storedb.BeginFunc(ctx, s.db, func(tx storedb.Tx) error {
			filter := "id=$2"
			if album {
				if err := lockAlbum(ctx, tx, owner, target); err != nil {
					return err
				}
				filter = "album_id=$2 AND visibility='private'"
			}
			rows, err := tx.Query(ctx, `SELECT id, visibility='private' AND status='ready' AND rights_confirmed_at IS NOT NULL
     FROM tracks WHERE owner_id=$1 AND removed_at IS NULL AND `+filter+` ORDER BY id FOR UPDATE`, owner, target)
			if err != nil {
				return err
			}
			type candidate struct {
				ID    int64
				Ready bool
			}
			tracks, err := storedb.CollectRows(rows, storedb.RowToStructByPos[candidate])
			if err != nil {
				return err
			}
			if !album && len(tracks) == 0 {
				return storedb.ErrNoRows
			}
			if in.At != nil && len(tracks) == 0 {
				return errSchedule
			}
			if publish && len(expected) != len(tracks) {
				return errChanged
			}
			ids := make([]int64, 0, len(tracks))
			for _, t := range tracks {
				if publish && !expected[t.ID] {
					return errChanged
				}
				if (publish || in.At != nil) && !t.Ready {
					return errSchedule
				}
				ids = append(ids, t.ID)
			}
			if publish {
				tag, err := tx.Exec(ctx, `UPDATE tracks SET visibility='public',published_at=now(6),scheduled_at=NULL
                  WHERE id IN (SELECT j.id FROM JSON_TABLE($1,'$[*]' COLUMNS(id BIGINT PATH '$')) j)`, ids)
				if err == nil && tag.RowsAffected() != int64(len(ids)) {
					return errChanged
				}
				return err
			}
			tag, err := tx.Exec(ctx, `UPDATE tracks SET scheduled_at=$1
    WHERE id IN (SELECT j.id FROM JSON_TABLE($2,'$[*]' COLUMNS(id BIGINT PATH '$')) j) AND ($1 IS NULL OR $1>now(6))`, in.At, ids)
			if err == nil && tag.RowsAffected() != int64(len(ids)) {
				return errTime
			}
			return err
		})
		switch {
		case errors.Is(err, errSchedule), errors.Is(err, errChanged):
			httpx.Error(w, 409, err.Error())
		case errors.Is(err, errTime):
			httpx.Error(w, 400, err.Error())
		case err != nil:
			respond(w, 0, nil, err)
		default:
			if publish {
				s.invalidate(ctx)
			}
			w.WriteHeader(http.StatusNoContent)
		}
	}
}

// PublishDue changes visibility and consumes the schedule in one transaction.
// Lock in the same order as album edits. Concurrent API replicas recheck the
// due predicates after waiting, so a release is never published twice.
func (s *Service) PublishDue(ctx context.Context) (int64, error) {
	tag, err := s.db.Exec(ctx, `UPDATE tracks SET visibility='public',published_at=now(6),scheduled_at=NULL WHERE scheduled_at<=now(6) AND visibility='private' AND status='ready' AND rights_confirmed_at IS NOT NULL AND removed_at IS NULL ORDER BY id`)
	if err == nil && tag.RowsAffected() > 0 {
		s.invalidate(ctx)
	}
	return tag.RowsAffected(), err
}

func (s *Service) RunReleases(ctx context.Context) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		run, cancel := context.WithTimeout(ctx, 10*time.Second)
		n, err := s.PublishDue(run)
		cancel()
		if err != nil && ctx.Err() == nil {
			slog.Error("publish scheduled tracks", "err", err)
		}
		if n > 0 {
			slog.Info("published scheduled tracks", "count", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
