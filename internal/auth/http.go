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

type Handler struct {
	svc            *Service
	googleVerifier *GoogleVerifier
}

func NewHandler(s *Service, google *GoogleVerifier) *Handler {
	return &Handler{
		svc:            s,
		googleVerifier: google,
	}
}

func (h *Handler) Routes(r chi.Router) {
	// Email authentication
	r.Post("/auth/email/start", h.emailStart(false))
	r.Post("/auth/signup/start", h.emailStart(true))
	r.Post("/auth/signup/verify", h.emailVerify(true))
	r.Post("/auth/signup/finish", h.finishSignup)
	r.Post("/auth/email/verify", h.emailVerify(false))

	// Google authentication
	r.Post("/auth/google", h.google)

	r.Group(func(r chi.Router) {
		r.Use(h.RequireAuth)
		r.Post("/auth/logout", h.logout)
		r.Get("/me", h.me)
	})
}

func (h *Handler) emailStart(signup bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Email string `json:"email"`
		}

		if httpx.Decode(r, &in) != nil {
			httpx.Error(w, 400, "bad request")
			return
		}

		switch err := h.svc.StartEmail(r.Context(), in.Email, signup); {
		case err == nil:
			httpx.JSON(w, 202, map[string]bool{"ok": true})
		case errors.Is(err, ErrInvalidEmail):
			httpx.Error(w, 400, "invalid email")
		case errors.Is(err, ErrRateLimited):
			httpx.Error(w, 429, "too many requests, try later")
		case errors.Is(err, ErrEmailTaken):
			httpx.Error(w, http.StatusConflict, ErrEmailTaken.Error())
		case errors.Is(err, ErrEmailDelivery):
			slog.Error("verification email delivery failed", "err", err)
			httpx.Error(w, http.StatusServiceUnavailable, "We couldn't send your verification code. Please try again later.")
		default:
			slog.Error("email start", "err", err)
			httpx.Error(w, 500, "internal error")
		}
	}

}
func (h *Handler) emailVerify(signup bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Email string `json:"email"`
			Code  string `json:"code"`
		}

		if httpx.Decode(r, &in) != nil {
			httpx.Error(w, 400, "bad request")
			return
		}

		token, user, err := h.svc.VerifyEmail(
			r.Context(),
			in.Email,
			in.Code,
			r.UserAgent(), signup,
		)

		if errors.Is(err, ErrInvalidCode) {
			httpx.Error(w, 401, "invalid or expired code")
			return
		}

		if err != nil {
			slog.Error("email verify", "err", err)
			httpx.Error(w, 500, "internal error")
			return
		}

		if signup {
			httpx.JSON(w, 200, map[string]string{"grant": token})
			return
		}
		httpx.JSON(w, 200, map[string]any{
			"token": token,
			"user":  user,
		})
	}

}

// ---------- Google authentication ----------

// Google Login
// @Summary Login with Google
// @Description Authenticate using Google ID token
// @Tags Authentication
// @Accept json
// @Produce json
// @Param request body object true "Google ID Token"
// @Success 200 {object} map[string]interface{}
// @Failure 400 {object} map[string]string
// @Failure 401 {object} map[string]string
// @Failure 403 {object} map[string]string
// @Failure 500 {object} map[string]string
// @Router /auth/google [post]
func (h *Handler) google(w http.ResponseWriter, r *http.Request) {
	var in struct {
		IDToken string `json:"id_token"`
	}

	if httpx.Decode(r, &in) != nil || in.IDToken == "" {
		httpx.Error(w, 400, "bad request")
		return
	}

	c, err := h.googleVerifier.Verify(r.Context(), in.IDToken)
	if err != nil {
		slog.Warn("google verify failed", "err", err)
		httpx.Error(w, 401, "invalid google token")
		return
	}

	token, user, err := h.svc.LoginWithProvider(
		r.Context(),
		"google",
		c.Sub,
		c.Email,
		c.EmailVerified,
		c.Name,
		r.UserAgent(),
	)

	if errors.Is(err, ErrUnverified) {
		httpx.Error(w, 403, "google email not verified")
		return
	}

	if err != nil {
		slog.Error("google login", "err", err)
		httpx.Error(w, 500, "internal error")
		return
	}

	httpx.JSON(w, 200, map[string]any{
		"token": token,
		"user":  user,
	})
}

// ---------- User ----------

func (h *Handler) me(w http.ResponseWriter, r *http.Request) {
	httpx.JSON(w, 200, UserFrom(r.Context()))
}

func (h *Handler) logout(w http.ResponseWriter, r *http.Request) {
	_ = h.svc.Logout(r.Context(), bearer(r))
	httpx.JSON(w, 200, map[string]bool{"ok": true})
}

// ---------- Middleware ----------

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

		next.ServeHTTP(
			w,
			r.WithContext(context.WithValue(r.Context(), ctxKey{}, u)),
		)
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
