package auth

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"

	"musicapp/internal/platform/httpx"
)

func (h *Handler) me(w http.ResponseWriter, r *http.Request) {
	httpx.JSON(w, 200, UserFrom(r.Context()))
}

type profilePatch struct {
	Name *string `json:"display_name"`
	Bio  *string `json:"bio"`
}

func (p *profilePatch) decode(body io.Reader) bool {
	d := json.NewDecoder(body)
	d.DisallowUnknownFields()
	if d.Decode(p) != nil || d.Decode(new(any)) != io.EOF || (p.Name == nil && p.Bio == nil) {
		return false
	}
	if p.Name != nil {
		*p.Name = strings.TrimSpace(*p.Name)
		if *p.Name == "" || utf8.RuneCountInString(*p.Name) > 100 || strings.ContainsAny(*p.Name, "\r\n") {
			return false
		}
	}
	if p.Bio != nil {
		*p.Bio = strings.TrimSpace(*p.Bio)
		if utf8.RuneCountInString(*p.Bio) > 500 {
			return false
		}
	}
	return true
}

func (h *Handler) editProfile(w http.ResponseWriter, r *http.Request) {
	var p profilePatch
	if !p.decode(http.MaxBytesReader(w, r.Body, 8192)) {
		httpx.Error(w, 400, "provide a display name (1–100 characters) or bio (up to 500 characters)")
		return
	}
	var u User
	err := h.svc.db.WriteRow(r.Context(), "UPDATE users SET display_name=COALESCE($1,display_name),bio=COALESCE($2,bio) WHERE id=$3",
		"SELECT id,email,display_name,bio,avatar_url FROM users WHERE id=$3", p.Name, p.Bio, UserFrom(r.Context()).ID).
		Scan(&u.ID, &u.Email, &u.DisplayName, &u.Bio, &u.AvatarURL)
	if err != nil {
		httpx.Error(w, 503, "could not update profile")
		return
	}
	httpx.JSON(w, 200, u)
}
