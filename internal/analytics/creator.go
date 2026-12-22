package analytics

import (
	_ "embed"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"musicapp/internal/auth"
	"musicapp/internal/platform/httpx"
	storedb "musicapp/internal/platform/mysqlstore"
)

// Creator totals and per-track counts share one database snapshot. Listener
// identifiers are used only for aggregation and never returned.
func (h Handler) creator(w http.ResponseWriter, r *http.Request) {
	h.artistReport(w, r, dashboardSQL)
}

//go:embed audience.sql
var audienceSQL string

func (h Handler) audience(w http.ResponseWriter, r *http.Request) {
	h.artistReport(w, r, audienceSQL)
}

func (h Handler) artistReport(w http.ResponseWriter, r *http.Request, query string) {
	days := 30
	if q := r.URL.Query(); q.Has("days") {
		days = 0
		if len(q["days"]) == 1 {
			days, _ = strconv.Atoi(q.Get("days"))
		}
	}
	if days < 1 || days > 365 {
		httpx.Error(w, 400, "days must be 1 to 365")
		return
	}
	var data json.RawMessage
	err := h.DB.QueryRow(r.Context(), query, auth.UserFrom(r.Context()).ID, days).Scan(&data)
	if errors.Is(err, storedb.ErrNoRows) {
		httpx.Error(w, 404, "artist profile not found")
		return
	}
	if err != nil {
		slog.Error("creator analytics", "err", err)
		httpx.Error(w, 500, "internal error")
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	httpx.JSON(w, 200, data)
}

const dashboardSQL = `
 WITH owned AS (SELECT id,title FROM tracks WHERE owner_id=$1 AND removed_at IS NULL),
 events AS (
 SELECT p.track_id,p.user_id,p.seconds_listened FROM plays p JOIN owned t ON t.id=p.track_id
 WHERE p.played_at<now(6) AND p.played_at>=now(6)-INTERVAL $2 DAY
 ),
 stats AS (
 SELECT track_id,count(*) plays,count(DISTINCT user_id) listeners, sum(seconds_listened) seconds
 FROM events GROUP BY track_id
 ),
 songs AS (
 SELECT t.id,t.title,coalesce(s.plays,0) plays,coalesce(s.listeners,0) unique_listeners,
 coalesce(s.seconds,0) seconds_listened,
 (SELECT count(*) FROM liked_tracks WHERE track_id=t.id) likes
 FROM owned t LEFT JOIN stats s ON t.id=s.track_id
 )
 SELECT JSON_OBJECT(
 'days',$2,'followers',(SELECT count(*) FROM artist_follows WHERE artist_id=a.id),
 'tracks_total',(SELECT count(*) FROM owned),
 'likes',(SELECT coalesce(sum(likes),0) FROM songs),
 'plays',(SELECT count(*) FROM events),
 'unique_listeners',(SELECT count(DISTINCT user_id) FROM events),
 'seconds_listened',(SELECT coalesce(sum(seconds_listened),0) FROM events),
 'top_tracks',coalesce((SELECT CAST(CONCAT('[',GROUP_CONCAT(JSON_OBJECT('id',s.id,'title',s.title,'plays',s.plays,'unique_listeners',s.unique_listeners,'seconds_listened',s.seconds_listened,'likes',s.likes) ORDER BY s.plays DESC,s.id DESC),']') AS JSON)
    FROM (SELECT * FROM songs WHERE plays>0 ORDER BY plays DESC,id DESC LIMIT 5) s),JSON_ARRAY()),
 'tracks',coalesce((SELECT CAST(CONCAT('[',GROUP_CONCAT(JSON_OBJECT('id',s.id,'title',s.title,'plays',s.plays,'unique_listeners',s.unique_listeners,'seconds_listened',s.seconds_listened,'likes',s.likes) ORDER BY s.plays DESC,s.id DESC),']') AS JSON) FROM songs s),JSON_ARRAY()))
 FROM artists a WHERE a.owner_id=$1`
