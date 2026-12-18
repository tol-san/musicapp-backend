package analytics

import (
	"encoding/json"
	"log/slog"
	"net/http"

	"github.com/jackc/pgx/v5"

	"musicapp/internal/auth"
	"musicapp/internal/platform/httpx"
	"musicapp/internal/trackinfo"
)

// Select the latest play per track before pagination so a song cannot appear
// multiple times across pages of recently played music.
const recentPlays = `SELECT DISTINCT ON (track_id) id,track_id,played_at,seconds_listened
 FROM plays WHERE user_id=$1 ORDER BY track_id,played_at DESC,id DESC`
const allPlays = `SELECT id,track_id,played_at,seconds_listened FROM plays WHERE user_id=$1`

func (h Handler) history(recent bool) http.HandlerFunc {
	source := allPlays
	if recent {
		source = recentPlays
	}
	query := `SELECT ` + trackinfo.Card + ` || jsonb_build_object('play_id',p.id,'played_at',p.played_at,
 'seconds_listened',p.seconds_listened)
 FROM (` + source + `) p JOIN published_tracks t ON t.id=p.track_id
 ORDER BY p.played_at DESC,p.id DESC LIMIT $2 OFFSET $3`
	return func(w http.ResponseWriter, r *http.Request) {
		limit, offset, ok := httpx.Page(w, r)
		if !ok {
			return
		}
		rows, err := h.DB.Query(r.Context(), query, auth.UserFrom(r.Context()).ID, limit, offset)
		var items []json.RawMessage
		if err == nil {
			items, err = pgx.CollectRows(rows, pgx.RowTo[json.RawMessage])
		}
		if err != nil {
			slog.Error("listening history", "err", err)
			httpx.Error(w, 500, "internal error")
			return
		}
		w.Header().Set("Cache-Control", "private, no-store")
		httpx.JSON(w, 200, items)
	}
}
