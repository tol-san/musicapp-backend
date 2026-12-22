package catalog

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"musicapp/internal/auth"
	"musicapp/internal/platform/httpx"
	storedb "musicapp/internal/platform/mysqlstore"
)

var usernameRE = regexp.MustCompile("^[a-z0-9_]{3,32}$")

type Artist struct {
	ID       int64   `json:"id"`
	Name     string  `json:"name"`
	Username string  `json:"username"`
	Bio      string  `json:"bio"`
	Image    *string `json:"image_url"`
}

func respond(w http.ResponseWriter, code int, v any, err error) {

	switch {
	case err == nil:
		httpx.JSON(w, code, v)
	case errors.Is(err, storedb.ErrNoRows):
		httpx.Error(w, 404, "not found")
	case storedb.Duplicate(err):
		httpx.Error(w, 409, "profile or username already exists")
	default:
		slog.Error("catalog", "err", err)
		httpx.Error(w, 500, "internal error")
	}
}

func uid(r *http.Request) int64 { return auth.UserFrom(r.Context()).ID }

func id(r *http.Request) int64 { v, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64); return v }

func (s *Service) Routes(r chi.Router) {
	s.releaseRoutes(r)
	s.discoveryRoutes(r)
	s.browseRoutes(r)
	r.Patch("/me/artist", s.editArtist)
	r.Patch("/tracks/{id}", s.editTrack)
	r.Patch("/albums/{id}", s.editAlbum)
	r.Delete("/albums/{id}", s.deleteAlbum)
	r.Put("/me/avatar", s.uploadArtwork(listenerAvatar))
	r.Delete("/me/avatar", s.removeAvatar)
	r.Put("/me/artist/image", s.uploadArtwork(artistImage))
	r.Put("/albums/{id}/cover", s.uploadArtwork(albumCover))
	r.Put("/tracks/{id}/cover", s.uploadArtwork(trackCover))
	r.Post("/artists", s.createArtist)
	r.Get("/me/artist", s.profile)
	r.Post("/albums", s.createAlbum)
	r.Get("/me/albums", s.albums)
	r.Get("/me/tracks", s.tracks)
	r.Get("/tracks/{id}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		data, err := s.TrackCard(r.Context(), uid(r), id(r))
		respond(w, 200, data, err)
	})
	r.Post("/tracks/{id}/publish", s.publish(true))
	r.Post("/tracks/{id}/unpublish", s.publish(false))
	r.Delete("/tracks/{id}", s.remove(false))
}

func (s *Service) AdminRoutes(r chi.Router) { r.Delete("/tracks/{id}", s.remove(true)) }

func (s *Service) createArtist(w http.ResponseWriter, r *http.Request) {
	var a Artist
	if httpx.Decode(r, &a) != nil {
		httpx.Error(w, 400, "invalid profile")
		return
	}
	a.Image = nil
	a.Name = strings.TrimSpace(a.Name)
	a.Username = strings.ToLower(strings.TrimSpace(a.Username))
	if !usernameRE.MatchString(a.Username) || a.Name == "" || len(a.Name) > 120 || len(a.Bio) > 2000 {
		httpx.Error(w, 400, "provide a name and a 3-32 character username (letters, digits, underscore)")
		return
	}
	err := s.db.InsertID(r.Context(), `INSERT INTO artists(owner_id,name,username,bio)
 SELECT id,$2,$3,$4 FROM users WHERE id=$1 AND email_verified_at IS NOT NULL`, uid(r), a.Name, a.Username, a.Bio).Scan(&a.ID)
	if errors.Is(err, storedb.ErrNoRows) {
		httpx.Error(w, 403, "verify email first")
		return
	}
	respond(w, 201, a, err)
}

func (s *Service) profile(w http.ResponseWriter, r *http.Request) {
	var a Artist
	err := s.db.QueryRow(r.Context(), "SELECT id,name,username,coalesce(bio,''),image_url FROM artists WHERE owner_id=$1", uid(r)).Scan(&a.ID, &a.Name, &a.Username, &a.Bio, &a.Image)
	respond(w, 200, a, err)
}

type Album struct {
	ID      int64   `json:"id"`
	Title   string  `json:"title"`
	Cover   *string `json:"cover_url"`
	Release *string `json:"release_date"`
}

func (s *Service) createAlbum(w http.ResponseWriter, r *http.Request) {
	var a Album
	if httpx.Decode(r, &a) != nil || strings.TrimSpace(a.Title) == "" || len(a.Title) > 200 {
		httpx.Error(w, 400, "invalid album title")
		return
	}
	a.Title = strings.TrimSpace(a.Title)
	a.Cover = nil
	if !validDate(a.Release) {
		httpx.Error(w, 400, "invalid release date")
		return
	}
	err := s.db.InsertID(r.Context(), "INSERT INTO albums(artist_id,title,release_date) SELECT id,$2,$3 FROM artists WHERE owner_id=$1", uid(r), a.Title, a.Release).Scan(&a.ID)
	respond(w, 201, a, err)
}

func (s *Service) albums(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.Query(r.Context(), "SELECT al.id,al.title,al.cover_url,CAST(al.release_date AS CHAR) FROM albums al JOIN artists a ON a.id=al.artist_id WHERE a.owner_id=$1 ORDER BY al.id DESC", uid(r))
	if err != nil {
		respond(w, 0, nil, err)
		return
	}
	all, err := storedb.CollectRows(rows, storedb.RowToStructByPos[Album])
	respond(w, 200, all, err)
}

func (s *Service) tracks(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	s.list(w, r, `SELECT `+studioCard+` FROM tracks t WHERE owner_id=$1 AND removed_at IS NULL ORDER BY id DESC`, uid(r))
}

func (s *Service) publish(public bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var t json.RawMessage
		err := s.db.WriteRow(r.Context(), `UPDATE tracks AS t SET
 scheduled_at=NULL,visibility=CASE WHEN $3 THEN 'public' ELSE 'private' END,
 published_at=CASE WHEN $3 THEN coalesce(published_at,now(6)) END
 WHERE id=$2 AND owner_id=$1 AND removed_at IS NULL AND (NOT $3 OR (status='ready' AND rights_confirmed_at IS NOT NULL))
`, `SELECT `+studioCard+` FROM tracks t WHERE t.id=$2`, uid(r), id(r), public).Scan(&t)
		if public && errors.Is(err, storedb.ErrNoRows) {
			var own bool
			err = s.db.QueryRow(r.Context(), "SELECT EXISTS(SELECT 1 FROM tracks WHERE id=$1 AND owner_id=$2 AND removed_at IS NULL)", id(r), uid(r)).Scan(&own)
			if err == nil && own {
				httpx.Error(w, 409, "track not ready")
				return
			}
			if err == nil {
				err = storedb.ErrNoRows
			}
		}
		if err == nil {
			s.invalidate(r.Context())
		}
		respond(w, 200, t, err)
	}
}

func (s *Service) remove(admin bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// A stale Studio screen must not delete a track that has since recovered.
		failedOnly := r.URL.Query().Get("only_failed") == "true"
		var cover *string
		err := s.db.WriteRow(r.Context(), `UPDATE tracks SET removed_at=now(6),scheduled_at=NULL,visibility='private',published_at=NULL
 WHERE id=$1 AND (owner_id=$2 OR $3) AND removed_at IS NULL AND (NOT $4 OR status='failed')`, `SELECT cover_url FROM tracks WHERE id=$1`, id(r), uid(r), admin, failedOnly).Scan(&cover)
		if err != nil {
			respond(w, 0, nil, err)
			return
		}
		s.art.discard(r.Context(), cover)
		s.invalidate(r.Context())
		w.WriteHeader(204)
	}
}
