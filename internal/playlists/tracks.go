package playlists

import (
	"context"
	"net/http"

	"github.com/jackc/pgx/v5"
)

type operation int

const (
	add operation = iota
	remove
	reorder
)

func (h Handler) change(op operation) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var track int64
		var order []int64
		switch op {
		case add:
			var in struct {
				ID int64 `json:"track_id"`
			}
			if !decode(r, &in) || in.ID <= 0 {
				reply(w, 0, nil, errInput)
				return
			}
			track = in.ID
		case remove:
			track = param(r, "track_id")
			if track == 0 {
				reply(w, 0, nil, errInput)
				return
			}
		case reorder:
			var in struct {
				IDs []int64 `json:"track_ids"`
			}
			if !decode(r, &in) || in.IDs == nil {
				reply(w, 0, nil, errOrder)
				return
			}
			order = in.IDs
		}
		ctx := r.Context()
		id := param(r, "id")
		err := pgx.BeginFunc(ctx, h.DB, func(tx pgx.Tx) error {
			// Serialize all edits on the parent. The updated_at trigger runs here,
			// and any validation failure rolls back this touch as well.
			tag, err := tx.Exec(ctx, "UPDATE playlists SET updated_at=now() WHERE id=$1 AND user_id=$2", id, user(r))
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				return pgx.ErrNoRows
			}
			switch op {
			case add:
				return appendTrack(ctx, tx, id, track)
			case remove:
				return removeTrack(ctx, tx, id, track)
			default:
				return reorderTracks(ctx, tx, id, order)
			}
		})
		reply(w, 204, nil, err)
	}
}

func appendTrack(ctx context.Context, tx pgx.Tx, id, track int64) error {
	tag, err := tx.Exec(ctx, `INSERT INTO playlist_tracks(playlist_id,track_id,position)
 SELECT $1,id,(SELECT coalesce(max(position),-1)+1 FROM playlist_tracks WHERE playlist_id=$1)
 FROM published_tracks WHERE id=$2
 ON CONFLICT (playlist_id,track_id) DO NOTHING`, id, track)
	if err != nil {
		return err
	}
	if tag.RowsAffected() > 0 {
		return nil
	}
	var exists bool
	if err := tx.QueryRow(ctx, "SELECT EXISTS(SELECT FROM published_tracks WHERE id=$1)", track).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return pgx.ErrNoRows
	}
	return errDuplicate
}

func removeTrack(ctx context.Context, tx pgx.Tx, id, track int64) error {
	var pos int
	if err := tx.QueryRow(ctx, "DELETE FROM playlist_tracks WHERE playlist_id=$1 AND track_id=$2 RETURNING position", id, track).Scan(&pos); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, "UPDATE playlist_tracks SET position=position-1 WHERE playlist_id=$1 AND position>$2", id, pos)
	return err
}

// Preserve the slots of tracks that have since gone private. The client only
// sees published tracks and must supply a complete permutation of those IDs.
func reorderTracks(ctx context.Context, tx pgx.Tx, id int64, order []int64) error {
	rows, err := tx.Query(ctx, `SELECT pt.track_id,pt.position FROM playlist_tracks pt
 JOIN published_tracks t ON t.id=pt.track_id WHERE pt.playlist_id=$1 ORDER BY pt.position`, id)
	if err != nil {
		return err
	}
	defer rows.Close()
	remaining := make(map[int64]bool)
	positions := make([]int32, 0, len(order))
	for rows.Next() {
		var track int64
		var pos int32
		if err := rows.Scan(&track, &pos); err != nil {
			return err
		}
		remaining[track] = true
		positions = append(positions, pos)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(positions) != len(order) {
		return errOrder
	}
	for _, track := range order {
		if !remaining[track] {
			return errOrder
		}
		delete(remaining, track)
	}
	_, err = tx.Exec(ctx, `UPDATE playlist_tracks pt SET position=m.pos
 FROM unnest($2::bigint[],$3::int[]) AS m(track_id,pos)
 WHERE pt.playlist_id=$1 AND pt.track_id=m.track_id`, id, order, positions)
	return err
}
