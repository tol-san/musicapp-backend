// Package analytics records qualified plays and track reports.
package analytics

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"

	"musicapp/internal/auth"
	"musicapp/internal/platform/cache"
	"musicapp/internal/platform/httpx"
	storedb "musicapp/internal/platform/mysqlstore"
)

type Handler struct {
	DB    *storedb.Pool
	Cache *cache.Store
}

func (h Handler) Routes(r chi.Router) {
	r.Post("/plays", h.play)
	r.Get("/me/analytics", h.creator)
	r.Get("/me/analytics/audience", h.audience)
	r.Get("/me/recently-played", h.history(true))
	r.Get("/me/history", h.history(false))
	r.Post("/reports", h.report)
}

const playWindow = 5 * time.Minute

var errTooShort = errors.New("listen for 30 seconds or half the track first")

func (h Handler) play(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Track   int64   `json:"track_id"`
		Seconds int     `json:"seconds_listened"`
		Country *string `json:"country_code"`
	}
	if httpx.Decode(r, &in) != nil || in.Track <= 0 || in.Seconds < 1 {
		httpx.Error(w, 400, "track_id and seconds_listened required")
		return
	}
	var country string
	if in.Country != nil {
		var ok bool
		country, ok = httpx.Country(*in.Country)
		if !ok {
			httpx.Error(w, 400, "country_code must be a two-letter code")
			return
		}
	}
	counted, err := h.record(r.Context(), auth.UserFrom(r.Context()).ID, in.Track, in.Seconds, country)
	switch {
	case errors.Is(err, storedb.ErrNoRows):
		httpx.Error(w, 404, "track unavailable")
	case errors.Is(err, errTooShort):
		httpx.Error(w, 422, err.Error())
	case err != nil:
		slog.Error("record play", "err", err)
		httpx.Error(w, 500, "internal error")
	default:
		httpx.JSON(w, 200, map[string]bool{"counted": counted})
	}
}

func (h Handler) record(ctx context.Context, uid, track int64, seconds int, country string) (bool, error) {
	pair := fmt.Sprintf("%d:%d", uid, track)
	key := h.Cache.Prefix + "play:" + pair
	if h.Cache.Client.Exists(ctx, key).Val() > 0 {
		return false, nil
	}

	// Redis is a fast rejection path. The transaction also prevents double counting
	// simultaneous misses, including immediately after a Redis restart.
	tx, err := h.DB.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "INSERT INTO transaction_locks VALUES (UNHEX(SHA2(CONCAT('play:', $1),256))) ON DUPLICATE KEY UPDATE lock_key=lock_key", pair); err != nil {
		return false, err
	}
	var duration int
	if err = tx.QueryRow(ctx, "SELECT duration_sec FROM published_tracks WHERE id=$1 FOR SHARE", track).Scan(&duration); err != nil {
		return false, err
	}
	if seconds < min(30, (duration+1)/2) {
		return false, errTooShort
	}
	var last *time.Time
	var now time.Time
	if err = tx.QueryRow(ctx, `SELECT now(6),max(played_at) FROM plays WHERE user_id=$1 AND track_id=$2`, uid, track).Scan(&now, &last); err != nil {
		return false, err
	}
	counted := last == nil || now.Sub(*last) >= playWindow
	ttl := playWindow
	if counted {
		if _, err = tx.Exec(ctx, `INSERT INTO plays(user_id,track_id,played_at,seconds_listened,country_code) VALUES($1,$2,$3,$4,NULLIF($5,''))`, uid, track, now, min(duration, seconds), country); err != nil {
			return false, err
		}
	} else {
		ttl -= now.Sub(*last)
	}
	if err = tx.Commit(ctx); err != nil {
		return false, err
	}
	if ttl > time.Millisecond {
		h.Cache.Client.SetNX(ctx, key, "1", ttl)
	}
	return counted, nil
}

func (h Handler) report(w http.ResponseWriter, r *http.Request) {
	uid := auth.UserFrom(r.Context()).ID
	if !h.Cache.Allow(w, r, "report", strconv.FormatInt(uid, 10), 5, time.Hour) {
		return
	}
	var in struct {
		Track  int64  `json:"track_id"`
		Reason string `json:"reason"`
	}
	if httpx.Decode(r, &in) != nil || in.Track <= 0 || strings.TrimSpace(in.Reason) == "" || utf8.RuneCountInString(in.Reason) > 1000 {
		httpx.Error(w, 400, "track_id and a reason of up to 1000 characters required")
		return
	}
	tag, err := h.DB.Exec(r.Context(), `INSERT INTO reports(reporter_id,track_id,reason)
 SELECT $1,id,$3 FROM published_tracks WHERE id=$2`, uid, in.Track, strings.TrimSpace(in.Reason))
	if storedb.Duplicate(err) {
		err = nil
		tag = 0
	}
	if err != nil {
		slog.Error("report", "err", err)
		httpx.Error(w, 500, "internal error")
		return
	}
	if tag.RowsAffected() == 0 {
		httpx.Error(w, 409, "track unavailable or already reported")
		return
	}
	httpx.JSON(w, 201, map[string]bool{"ok": true})
}
