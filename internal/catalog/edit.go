package catalog

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"musicapp/internal/platform/httpx"
	storedb "musicapp/internal/platform/mysqlstore"
)

// Nullable patch fields distinguish an omitted value from an explicit reset.
type optional[T any] struct {
	Set   bool
	Value *T
}

func (o *optional[T]) UnmarshalJSON(b []byte) error {
	o.Set = true
	return json.Unmarshal(b, &o.Value)
}
func decodePatch(r *http.Request, v any) bool {
	d := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	d.DisallowUnknownFields()
	return d.Decode(v) == nil && d.Decode(new(any)) == io.EOF
}
func validDate(date *string) bool {
	if date == nil {
		return true
	}
	_, err := time.Parse(time.DateOnly, *date)
	return err == nil
}
func validText(v *string, max int) bool {
	if v == nil {
		return true
	}
	*v = strings.TrimSpace(*v)
	return *v != "" && len(*v) <= max && !strings.ContainsRune(*v, 0)
}
func (s *Service) edited(w http.ResponseWriter, r *http.Request, data any, err error) {
	if err == nil {
		s.invalidate(r.Context())
	}
	respond(w, 200, data, err)
}

func (s *Service) editArtist(w http.ResponseWriter, r *http.Request) {
	var in struct{ Name, Username, Bio *string }
	if !decodePatch(r, &in) || (in.Name == nil && in.Username == nil && in.Bio == nil) || !validText(in.Name, 120) || (in.Bio != nil && (len(*in.Bio) > 2000 || strings.ContainsRune(*in.Bio, 0))) {
		httpx.Error(w, 400, "invalid artist profile")
		return
	}
	if in.Username != nil {
		*in.Username = strings.ToLower(strings.TrimSpace(*in.Username))
		if !usernameRE.MatchString(*in.Username) {
			httpx.Error(w, 400, "invalid username")
			return
		}
	}
	var a Artist
	err := s.db.WriteRow(r.Context(), `UPDATE artists SET name=coalesce($2,name),username=coalesce($3,username),
 bio=coalesce($4,bio) WHERE owner_id=$1`, `SELECT id,name,username,coalesce(bio,''),image_url FROM artists WHERE owner_id=$1`,
		uid(r), in.Name, in.Username, in.Bio).Scan(&a.ID, &a.Name, &a.Username, &a.Bio, &a.Image)
	s.edited(w, r, a, err)
}

func (s *Service) editTrack(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Title, Description *string
		Album              optional[int64]  `json:"album_id"`
		Release            optional[string] `json:"release_date"`
		Number             optional[int]    `json:"track_number"`
	}
	if !decodePatch(r, &in) || (in.Title == nil && in.Description == nil && !in.Album.Set && !in.Number.Set && !in.Release.Set) || !validDate(in.Release.Value) ||
		!validText(in.Title, 200) || (in.Description != nil && (len(*in.Description) > 4000 || strings.ContainsRune(*in.Description, 0))) ||
		(in.Number.Value != nil && (*in.Number.Value < 1 || *in.Number.Value > 9999)) ||
		(in.Album.Set && in.Album.Value == nil && in.Number.Value != nil) {
		httpx.Error(w, 400, "invalid track metadata")
		return
	}
	var t json.RawMessage
	err := s.db.WriteRow(r.Context(), `UPDATE tracks AS t SET
 title=coalesce($3,title),description=coalesce($4,description),
 release_date=CASE WHEN $9 THEN $10 ELSE release_date END,
 scheduled_at=CASE WHEN $5 AND NOT ($6 <=> album_id) THEN NULL ELSE scheduled_at END,
 album_id=CASE WHEN $5 THEN $6 ELSE album_id END,
 track_number=CASE WHEN $7 THEN $8 WHEN $5 AND $6 IS NULL THEN NULL ELSE track_number END
 WHERE id=$2 AND owner_id=$1 AND removed_at IS NULL
 AND ($6 IS NULL OR EXISTS(SELECT 1 FROM albums al JOIN artists a ON a.id=al.artist_id WHERE al.id=$6 AND a.owner_id=$1))
`, `SELECT `+studioCard+` FROM tracks t WHERE t.id=$2`, uid(r), id(r), in.Title, in.Description, in.Album.Set, in.Album.Value, in.Number.Set, in.Number.Value, in.Release.Set, in.Release.Value).Scan(&t)
	s.edited(w, r, t, err)
}

func (s *Service) editAlbum(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Title   *string
		Release optional[string] `json:"release_date"`
	}
	if !decodePatch(r, &in) || (in.Title == nil && !in.Release.Set) || !validText(in.Title, 200) || !validDate(in.Release.Value) {
		httpx.Error(w, 400, "invalid album metadata")
		return
	}
	var a Album
	err := s.db.WriteRow(r.Context(), `UPDATE albums SET title=coalesce($3,title),
 release_date=CASE WHEN $4 THEN $5 ELSE release_date END
 WHERE id=$1 AND artist_id=(SELECT id FROM artists WHERE owner_id=$2)
`, `SELECT id,title,cover_url,CAST(release_date AS CHAR) FROM albums WHERE id=$1`, id(r), uid(r), in.Title, in.Release.Set, in.Release.Value).Scan(&a.ID, &a.Title, &a.Cover, &a.Release)
	s.edited(w, r, a, err)
}

func (s *Service) deleteAlbum(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var cover *string
	err := storedb.BeginFunc(ctx, s.db, func(tx storedb.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT cover_url FROM albums WHERE id=$1 AND artist_id=(SELECT id FROM artists WHERE owner_id=$2) FOR UPDATE`, id(r), uid(r)).Scan(&cover); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "UPDATE tracks SET album_id=NULL,track_number=NULL,scheduled_at=NULL WHERE album_id=$1", id(r)); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "DELETE FROM albums WHERE id=$1", id(r))
		return err
	})
	if err != nil {
		respond(w, 0, nil, err)
		return
	}
	s.invalidate(ctx)
	s.art.discard(ctx, cover)
	w.WriteHeader(204)
}
