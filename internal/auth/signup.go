package auth

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"

	"musicapp/internal/platform/httpx"
	storedb "musicapp/internal/platform/mysqlstore"
)

func validPassword(password string) bool {
	return utf8.RuneCountInString(password) >= 8 && len(password) <= 72
}

type signupForm struct {
	Grant    string `json:"grant"`
	Password string `json:"password"`
	Name     string `json:"display_name"`
	News     bool   `json:"news_opt_in"`
	Sharing  bool   `json:"sharing_opt_in"`
}

func (h *Handler) finishSignup(w http.ResponseWriter, r *http.Request) {
	var in signupForm
	if httpx.Decode(r, &in) != nil || in.Grant == "" || strings.TrimSpace(in.Name) == "" || utf8.RuneCountInString(in.Name) > 100 || !validPassword(in.Password) {
		httpx.Error(w, 400, "Check your name and password")
		return
	}
	ctx := r.Context()
	tx, err := h.svc.db.Begin(ctx)
	if err != nil {
		httpx.Error(w, 500, "internal error")
		return
	}
	defer tx.Rollback(ctx)
	var email string
	err = tx.QueryRow(ctx, `SELECT email FROM login_tokens WHERE signup_grant=$1 AND signup AND expires_at>now(6) FOR UPDATE`, tokenHash(in.Grant)).Scan(&email)
	if err == nil {
		_, err = tx.Exec(ctx, "UPDATE login_tokens SET signup_grant=NULL WHERE signup_grant=$1", tokenHash(in.Grant))
	}
	if errors.Is(err, storedb.ErrNoRows) {
		httpx.Error(w, 401, "Verification expired. Go back and request a new code.")
		return
	}
	var user User
	var hash []byte
	if err == nil {
		hash, err = bcrypt.GenerateFromPassword([]byte(in.Password), bcrypt.DefaultCost)
	}
	if err == nil {
		err = tx.WriteRow(ctx, `INSERT INTO users(email,display_name,email_verified_at,password_hash,news_opt_in,sharing_opt_in,last_login_at)
 VALUES ($1,$2,now(6),$3,$4,$5,now(6))`, `SELECT id,email,display_name,bio,avatar_url FROM users WHERE id=LAST_INSERT_ID()`,
			email, strings.TrimSpace(in.Name), string(hash), in.News, in.Sharing).Scan(&user.ID, &user.Email, &user.DisplayName, &user.Bio, &user.AvatarURL)
		if storedb.Duplicate(err) {
			httpx.Error(w, http.StatusConflict, ErrEmailTaken.Error())
			return
		}
	}
	if err == nil {
		_, err = tx.Exec(ctx, `INSERT INTO auth_identities(user_id,provider,provider_user_id) VALUES ($1,'email',$2)`, user.ID, email)
	}
	var token string
	if err == nil {
		token, err = newSession(ctx, tx, user.ID, r.UserAgent())
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		slog.Error("signup failed", "err", err)
		httpx.Error(w, 500, "internal error")
		return
	}
	httpx.JSON(w, 201, map[string]any{"token": token, "user": user})
}
