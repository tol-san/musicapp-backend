package auth

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"musicapp/internal/platform/httpx"
)

type Handler struct{ svc *Service }

func NewHandler(s *Service) *Handler { return &Handler{svc: s} }

func (h *Handler) Routes(r chi.Router) {
	r.Post("/auth/email/start", h.emailStart)
	r.Post("/auth/email/verify", h.emailVerify)

	r.Group(func(r chi.Router) {
		r.Use(h.RequireAuth)
		r.Post("/auth/logout", h.logout)
		r.Get("/me", h.me)
	})
}

func (h *Handler) emailStart(w http.ResponseWriter, r *http.Request) {
	var in struct{ Email string `json:"email"` }
	if httpx.Decode(r, &in) != nil {
		httpx.Error(w, 400, "bad request")
		return
	}
	switch err := h.svc.StartEmail(r.Context(), in.Email); {
	case err == nil:
		httpx.JSON(w, 202, map[string]bool{"ok": true})
	case errors.Is(err, ErrInvalidEmail):
		httpx.Error(w, 400, "invalid email")
	case errors.Is(err, ErrRateLimited):
		httpx.Error(w, 429, "too many requests, try later")
	default:
		slog.Error("email start", "err", err)
		httpx.Error(w, 500, "internal error")
	}
}

func (h *Handler) emailVerify(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Email string `json:"email"`
		Code  string `json:"code"`
	}
	if httpx.Decode(r, &in) != nil {
		httpx.Error(w, 400, "bad request")
		return
	}
	token, user, err := h.svc.VerifyEmail(r.Context(), in.Email, in.Code, r.UserAgent())
	if errors.Is(err, ErrInvalidCode) {
		httpx.Error(w, 401, "invalid or expired code")
		return
	}
	if err != nil {
		slog.Error("email verify", "err", err)
		httpx.Error(w, 500, "internal error")
		return
	}
	httpx.JSON(w, 200, map[string]any{"token": token, "user": user})
}

func (h *Handler) me(w http.ResponseWriter, r *http.Request) {
	httpx.JSON(w, 200, UserFrom(r.Context()))
}

func (h *Handler) logout(w http.ResponseWriter, r *http.Request) {
	_ = h.svc.Logout(r.Context(), bearer(r))
	httpx.JSON(w, 200, map[string]bool{"ok": true})
}

// ---------- middleware ----------

type ctxKey struct{}

func (h *Handler) RequireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tok := bearer(r)
		if tok == "" {
			httpx.Error(w, 401, "unauthorized")
			return
		}
		u, err := h.svc.UserByToken(r.Context(), tok)
		if err != nil {
			httpx.Error(w, 401, "unauthorized")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, u)))
	})
}

func UserFrom(ctx context.Context) User {
	u, _ := ctx.Value(ctxKey{}).(User)
	return u
}

func bearer(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if strings.HasPrefix(h, "Bearer ") {
		return strings.TrimPrefix(h, "Bearer ")
	}
	return ""
}