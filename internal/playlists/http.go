// Package playlists handles personal libraries and shared playlists.
package playlists

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"

	"musicapp/internal/auth"
	"musicapp/internal/platform/httpx"
	storedb "musicapp/internal/platform/mysqlstore"
	"musicapp/internal/trackinfo"
)

type Handler struct{ DB *storedb.Pool }

// Routes must be mounted inside RequireAuth.
func (h Handler) Routes(r chi.Router) {
	r.Post("/playlists", h.create)
	r.Get("/me/playlists", h.mine)
	r.Get("/playlists/{id}", h.details)
	r.Patch("/playlists/{id}", h.update)
	r.Delete("/playlists/{id}", h.delete)
	r.Post("/playlists/{id}/tracks", h.change(add))
	r.Delete("/playlists/{id}/tracks/{track_id}", h.change(remove))
	r.Put("/playlists/{id}/tracks/order", h.change(reorder))
	r.Post("/tracks/{id}/like", h.like)
	r.Delete("/tracks/{id}/like", h.unlike)
	r.Get("/me/liked-tracks", h.liked)
}

type playlist struct {
	ID      int64     `json:"id"`
	Name    string    `json:"name"`
	Public  bool      `json:"is_public"`
	Created time.Time `json:"created_at"`
	Updated time.Time `json:"updated_at"`
}

const columns = "id,name,is_public,created_at,updated_at"

func (p *playlist) scan(row storedb.Row) error {
	return row.Scan(&p.ID, &p.Name, &p.Public, &p.Created, &p.Updated)
}

type metadata struct {
	Name   *string `json:"name"`
	Public *bool   `json:"is_public"`
}

func (m *metadata) valid() bool {
	if m.Name == nil {
		return m.Public != nil
	}
	*m.Name = strings.TrimSpace(*m.Name)
	return *m.Name != "" && utf8.RuneCountInString(*m.Name) <= 120 && !strings.ContainsRune(*m.Name, 0)
}
func decode(r *http.Request, v any) bool {
	d := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	d.DisallowUnknownFields()
	return d.Decode(v) == nil && d.Decode(new(any)) == io.EOF
}
func user(r *http.Request) int64 { return auth.UserFrom(r.Context()).ID }
func param(r *http.Request, name string) int64 {
	id, err := strconv.ParseInt(chi.URLParam(r, name), 10, 64)
	if err != nil || id <= 0 {
		return 0
	}
	return id
}

var errOrder = errors.New("track_ids must contain each available playlist track exactly once")
var errDuplicate = errors.New("track already in playlist")
var errInput = errors.New("invalid track request")

func reply(w http.ResponseWriter, code int, data any, err error) {
	switch {
	case errors.Is(err, storedb.ErrNoRows):
		httpx.Error(w, 404, "not found")
	case errors.Is(err, errOrder), errors.Is(err, errInput):
		httpx.Error(w, 400, err.Error())
	case errors.Is(err, errDuplicate):
		httpx.Error(w, 409, err.Error())
	case err != nil:
		slog.Error("library", "err", err)
		httpx.Error(w, 500, "internal error")
	case code == 204:
		w.WriteHeader(code)
	default:
		httpx.JSON(w, code, data)
	}
}
func (h Handler) create(w http.ResponseWriter, r *http.Request) {
	var m metadata
	if !decode(r, &m) || m.Name == nil || !m.valid() {
		httpx.Error(w, 400, "provide a playlist name of 1-120 characters")
		return
	}
	var p playlist
	err := p.scan(h.DB.WriteRow(r.Context(), "INSERT INTO playlists(user_id,name,is_public) VALUES($1,$2,coalesce($3,false))", "SELECT "+columns+" FROM playlists WHERE id=LAST_INSERT_ID()", user(r), m.Name, m.Public))
	reply(w, 201, p, err)
}

func (h Handler) mine(w http.ResponseWriter, r *http.Request) {
	rows, err := h.DB.Query(r.Context(), "SELECT "+columns+" FROM playlists WHERE user_id=$1 ORDER BY updated_at DESC,id DESC", user(r))
	if err != nil {
		reply(w, 0, nil, err)
		return
	}
	list, err := storedb.CollectRows(rows, storedb.RowToStructByPos[playlist])
	reply(w, 200, list, err)
}

func (h Handler) details(w http.ResponseWriter, r *http.Request) {
	var data json.RawMessage
	err := h.DB.QueryRow(r.Context(), `SELECT JSON_OBJECT(
 'id',p.id,'name',p.name,'is_public',CAST(IF(p.is_public,'true','false') AS JSON),'is_owner',CAST(IF(p.user_id=$1,'true','false') AS JSON),
 'created_at',DATE_FORMAT(p.created_at,'%Y-%m-%dT%H:%i:%s.%fZ'),'updated_at',DATE_FORMAT(p.updated_at,'%Y-%m-%dT%H:%i:%s.%fZ'),
 'tracks',COALESCE((SELECT CAST(CONCAT('[',GROUP_CONCAT(`+trackinfo.Card+` ORDER BY pt.position),']') AS JSON)
 FROM playlist_tracks pt JOIN published_tracks t ON t.id=pt.track_id
 WHERE pt.playlist_id=p.id),JSON_ARRAY()))
 FROM playlists p WHERE p.id=$2 AND (p.user_id=$1 OR p.is_public)`, user(r), param(r, "id")).Scan(&data)
	reply(w, 200, data, err)
}

func (h Handler) update(w http.ResponseWriter, r *http.Request) {
	var m metadata
	if !decode(r, &m) || !m.valid() {
		httpx.Error(w, 400, "provide a valid name or is_public")
		return
	}
	var p playlist
	err := p.scan(h.DB.WriteRow(r.Context(), `UPDATE playlists SET name=coalesce($3,name),is_public=coalesce($4,is_public)
 WHERE id=$1 AND user_id=$2`, `SELECT `+columns+` FROM playlists WHERE id=$1`, param(r, "id"), user(r), m.Name, m.Public))
	reply(w, 200, p, err)
}

func (h Handler) delete(w http.ResponseWriter, r *http.Request) {
	tag, err := h.DB.Exec(r.Context(), "DELETE FROM playlists WHERE id=$1 AND user_id=$2", param(r, "id"), user(r))
	if err == nil && tag.RowsAffected() == 0 {
		err = storedb.ErrNoRows
	}
	reply(w, 204, nil, err)
}

func (h Handler) like(w http.ResponseWriter, r *http.Request) {
	// A repeated like keeps its original timestamp and sort order.
	result, err := h.DB.Exec(r.Context(), `INSERT INTO liked_tracks(user_id,track_id) SELECT $2,id FROM published_tracks WHERE id=$1 ON DUPLICATE KEY UPDATE liked_at=liked_tracks.liked_at`, param(r, "id"), user(r))
	if err == nil && result == 0 {
		err = storedb.ErrNoRows
	}
	reply(w, 204, nil, err)
}

func (h Handler) unlike(w http.ResponseWriter, r *http.Request) {
	id := param(r, "id")
	if id == 0 {
		reply(w, 0, nil, errInput)
		return
	}
	_, err := h.DB.Exec(r.Context(), "DELETE FROM liked_tracks WHERE user_id=$1 AND track_id=$2", user(r), id)
	reply(w, 204, nil, err)
}

func (h Handler) liked(w http.ResponseWriter, r *http.Request) {
	var data json.RawMessage
	err := h.DB.QueryRow(r.Context(), `SELECT coalesce(CAST(CONCAT('[',GROUP_CONCAT(JSON_MERGE_PRESERVE(`+trackinfo.Card+`,JSON_OBJECT('liked_at',DATE_FORMAT(l.liked_at,'%Y-%m-%dT%H:%i:%s.%fZ')))
 ORDER BY l.liked_at DESC,l.track_id DESC),']') AS JSON),JSON_ARRAY())
 FROM liked_tracks l JOIN published_tracks t ON t.id=l.track_id WHERE l.user_id=$1`, user(r)).Scan(&data)
	reply(w, 200, data, err)
}
