// Package social manages listener-to-artist follows.
package social

import (
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"musicapp/internal/auth"
	"musicapp/internal/platform/httpx"
)

type Handler struct{ DB *pgxpool.Pool }

func (h Handler) Routes(r chi.Router) {
	r.Post("/artists/{id}/follow", h.follow)
	r.Delete("/artists/{id}/follow", h.follow)
	r.Get("/me/following", h.following)
}

func (h Handler) follow(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id < 1 {
		httpx.Error(w, 400, "invalid artist id")
		return
	}
	uid := auth.UserFrom(r.Context()).ID
	if r.Method == http.MethodDelete {
		_, err = h.DB.Exec(r.Context(), "DELETE FROM artist_follows WHERE user_id=$1 AND artist_id=$2", uid, id)
	} else {
		// Retrying a follow preserves the original timestamp and list order.
		var found bool
		err = h.DB.QueryRow(r.Context(), `
 WITH target AS (SELECT id FROM artists WHERE id=$2),
 inserted AS (INSERT INTO artist_follows(user_id,artist_id)
              SELECT $1,id FROM target ON CONFLICT DO NOTHING)
 SELECT EXISTS(SELECT FROM target)`, uid, id).Scan(&found)
		if err == nil && !found {
			httpx.Error(w, 404, "artist not found")
			return
		}
	}
	if err != nil {
		failure(w, err)
		return
	}
	w.WriteHeader(204)
}

type followedArtist struct {
	ID         int64     `json:"id"`
	Name       string    `json:"name"`
	Username   *string   `json:"username"`
	ImageURL   *string   `json:"image_url"`
	FollowedAt time.Time `json:"followed_at"`
}

func (h Handler) following(w http.ResponseWriter, r *http.Request) {
	limit, offset, ok := httpx.Page(w, r)
	if !ok {
		return
	}
	rows, err := h.DB.Query(r.Context(), `
 SELECT a.id,a.name,a.username,a.image_url,f.followed_at
 FROM artist_follows f JOIN artists a ON a.id=f.artist_id
 WHERE f.user_id=$1 ORDER BY f.followed_at DESC,f.artist_id DESC LIMIT $2 OFFSET $3`,
		auth.UserFrom(r.Context()).ID, limit, offset)
	if err != nil {
		failure(w, err)
		return
	}
	artists, err := pgx.CollectRows(rows, pgx.RowToStructByPos[followedArtist])
	if err != nil {
		failure(w, err)
		return
	}
	httpx.JSON(w, 200, artists)
}

func failure(w http.ResponseWriter, err error) {
	slog.Error("artist follow", "err", err)
	httpx.Error(w, 500, "internal error")
}
