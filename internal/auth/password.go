package auth

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"golang.org/x/crypto/bcrypt"

	"musicapp/internal/platform/httpx"
	storedb "musicapp/internal/platform/mysqlstore"
)

func (h *Handler) passwordLogin(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if httpx.Decode(r, &in) != nil || len(in.Email) > 254 || !signupEmailPattern.MatchString(normalizeEmail(in.Email)) || in.Password == "" || len(in.Password) > 72 {
		httpx.Error(w, 400, "Enter a valid email and password.")
		return
	}
	token, user, err := h.svc.loginPassword(r.Context(), normalizeEmail(in.Email), in.Password, r.UserAgent())
	switch {
	case errors.Is(err, ErrUnauthorized):
		httpx.Error(w, 401, "Incorrect email or password.")
	case errors.Is(err, ErrRateLimited):
		httpx.Error(w, 429, "Too many attempts. Try again in 15 minutes.")
	case err != nil:
		slog.Error("password login", "err", err)
		httpx.Error(w, 500, "Unable to log in. Please try again.")
	default:
		httpx.JSON(w, 200, map[string]any{"token": token, "user": user})
	}
}

// Spend comparable time on unknown accounts without creating users or sessions.
var dummyHash, _ = bcrypt.GenerateFromPassword([]byte("unused"), bcrypt.DefaultCost)

func (s *Service) loginPassword(ctx context.Context, email, password, ua string) (string, User, error) {
	// Reserve an attempt atomically before doing the expensive password check.
	var hash string
	var attempts int
	var user User
	err := s.db.WriteRow(ctx, `UPDATE users SET
 login_attempts=CASE WHEN login_window > now(6)-INTERVAL 15 minute THEN least(login_attempts+1,11) ELSE 1 END,
 login_window=CASE WHEN login_window > now(6)-INTERVAL 15 minute THEN login_window ELSE now(6) END
 WHERE email=$1 AND password_hash IS NOT NULL
`, `SELECT id,email,display_name,bio,avatar_url,password_hash,login_attempts FROM users WHERE email=$1`, email).Scan(&user.ID, &user.Email, &user.DisplayName, &user.Bio, &user.AvatarURL, &hash, &attempts)
	if errors.Is(err, storedb.ErrNoRows) {
		_ = bcrypt.CompareHashAndPassword(dummyHash, []byte(password))
		return "", User{}, ErrUnauthorized
	}
	if err != nil {
		return "", User{}, err
	}
	if attempts > 10 {
		return "", User{}, ErrRateLimited
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) != nil {
		return "", User{}, ErrUnauthorized
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return "", User{}, err
	}
	defer tx.Rollback(ctx)
	// A concurrent reset may have replaced the hash since the comparison.
	result, err := tx.Exec(ctx, "UPDATE users SET last_login_at=now(6),login_attempts=0 WHERE id=$1 AND password_hash=$2", user.ID, hash)
	if err != nil {
		return "", User{}, err
	}
	if result.RowsAffected() != 1 {
		return "", User{}, ErrUnauthorized
	}
	return createLoginSession(ctx, tx, user, ua)
}

func createLoginSession(ctx context.Context, tx storedb.Tx, user User, ua string) (string, User, error) {
	token, err := newSession(ctx, tx, user.ID, ua)
	if err != nil {
		return "", User{}, err
	}
	return token, user, tx.Commit(ctx)
}

var errResetGrant = errors.New("invalid or expired reset grant")

func (h *Handler) resetPassword(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Grant    string  `json:"grant"`
		Password string  `json:"password"`
		Confirm  *string `json:"confirm_password"`
		Email    string  `json:"email"`
		Code     string  `json:"code"`
	}
	if httpx.Decode(r, &in) != nil || (in.Grant == "" && (in.Email == "" || in.Code == "")) || (in.Grant != "" && (in.Code != "" || in.Email != "")) {
		httpx.Error(w, 400, "bad request")
		return
	}
	if !validPassword(in.Password) {
		httpx.Error(w, 400, "Use at least 8 characters and at most 72 bytes.")
		return
	}
	if in.Confirm != nil && *in.Confirm != in.Password {
		httpx.Error(w, 400, "Passwords do not match.")
		return
	}
	if in.Grant == "" {
		token, user, err := h.svc.VerifyEmail(r.Context(), in.Email, in.Code, r.UserAgent(), passwordReset, in.Password)
		writeEmailResult(w, token, user, err)
		return
	}
	token, user, err := h.svc.redeemResetGrant(r.Context(), in.Grant, in.Password, r.UserAgent())
	writeEmailResult(w, token, user, err)
}

func (s *Service) redeemResetGrant(ctx context.Context, grant, password, ua string) (string, User, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return "", User{}, err
	}
	defer tx.Rollback(ctx)
	var email string
	err = tx.QueryRow(ctx, `SELECT email FROM login_tokens WHERE reset_grant=$1 AND password_reset AND consumed_at IS NOT NULL AND expires_at>now(6) FOR UPDATE`, tokenHash(grant)).Scan(&email)
	if err == nil {
		_, err = tx.Exec(ctx, "UPDATE login_tokens SET reset_grant=NULL WHERE reset_grant=$1", tokenHash(grant))
	}
	if errors.Is(err, storedb.ErrNoRows) {
		return "", User{}, errResetGrant
	}
	if err != nil {
		return "", User{}, err
	}
	return s.changePassword(ctx, tx, email, password, ua)
}

func (s *Service) changePassword(ctx context.Context, tx storedb.Tx, email, password, ua string) (string, User, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", User{}, err
	}
	var user User
	err = tx.WriteRow(ctx, `UPDATE users SET password_hash=$2, login_attempts=0, last_login_at=now(6)
 WHERE email=$1 AND password_hash IS NOT NULL`, `SELECT id,email,display_name,bio,avatar_url FROM users WHERE email=$1`, email, string(hash)).Scan(&user.ID, &user.Email, &user.DisplayName, &user.Bio, &user.AvatarURL)
	if err != nil {
		return "", User{}, err
	}
	rows, err := tx.Query(ctx, "SELECT token_hash FROM sessions WHERE user_id=$1 AND revoked_at IS NULL AND expires_at>now(6) FOR UPDATE", user.ID)
	if err != nil {
		return "", User{}, err
	}
	hashes, err := storedb.CollectRows(rows, storedb.RowTo[string])
	if err != nil {
		return "", User{}, err
	}
	if _, err = tx.Exec(ctx, "UPDATE sessions SET revoked_at=now(6) WHERE user_id=$1 AND revoked_at IS NULL", user.ID); err != nil {
		return "", User{}, err
	}
	if err = s.revokeCached(ctx, hashes); err != nil {
		return "", User{}, err
	}
	return createLoginSession(ctx, tx, user, ua)
}
