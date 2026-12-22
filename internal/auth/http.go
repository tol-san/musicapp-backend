package auth

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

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
	ip := h.svc.cache.ByIP
	send := r.With(ip("send-code", 30, time.Hour))
	verify := r.With(ip("verify-code", 60, 15*time.Minute))
	r.Post("/auth/login", h.passwordLogin)
	send.Post("/auth/password/start", h.emailStart(passwordReset))
	verify.Post("/auth/password/verify", h.emailVerify(passwordReset))
	verify.Post("/auth/password/reset", h.resetPassword)

	// Email authentication
	send.Post("/auth/email/start", h.emailStart(emailLogin))
	send.With(ip("signup-start", 10, time.Hour)).Post("/auth/signup/start", h.emailStart(emailSignup))
	verify.Post("/auth/signup/verify", h.emailVerify(emailSignup))
	r.With(ip("signup-finish", 15, time.Hour)).Post("/auth/signup/finish", h.finishSignup)
	verify.Post("/auth/email/verify", h.emailVerify(emailLogin))

	// Google authentication
	r.With(ip("google", 60, time.Hour)).Post("/auth/google", h.google)

	r.Group(func(r chi.Router) {
		r.Use(h.RequireAuth)
		r.Post("/auth/logout", h.logout)
		r.Get("/me", h.me)
		r.Patch("/me", h.editProfile)
	})
}

func (h *Handler) emailStart(purpose emailPurpose) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Email string `json:"email"`
		}

		if httpx.Decode(r, &in) != nil {
			httpx.Error(w, 400, "bad request")
			return
		}

		email := normalizeEmail(in.Email)
		if purpose == passwordReset && !h.svc.cache.Allow(w, r, "reset-cooldown", email, 1, 30*time.Second) {
			return
		}
		if !h.svc.cache.Allow(w, r, "email:"+strconv.Itoa(int(purpose)), email, 5, time.Hour) {
			return
		}
		switch err := h.svc.StartEmail(r.Context(), in.Email, purpose); {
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
func (h *Handler) emailVerify(purpose emailPurpose) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Email string `json:"email"`
			Code  string `json:"code"`
		}
		if httpx.Decode(r, &in) != nil || in.Email == "" || in.Code == "" {
			httpx.Error(w, 400, "bad request")
			return
		}
		token, user, err := h.svc.VerifyEmail(r.Context(), in.Email, in.Code, r.UserAgent(), purpose, "")
		if err == nil && purpose != emailLogin {
			httpx.JSON(w, 200, map[string]string{"grant": token})
			return
		}
		writeEmailResult(w, token, user, err)
	}
}

func writeEmailResult(w http.ResponseWriter, token string, user User, err error) {
	switch {
	case errors.Is(err, ErrInvalidCode):
		httpx.Error(w, 401, "invalid or expired code")
	case errors.Is(err, errResetGrant):
		httpx.Error(w, 401, "Reset expired. Request a new code.")
	case err != nil:
		slog.Error("email verification failed", "err", err)
		httpx.Error(w, 500, "internal error")
	default:
		httpx.JSON(w, 200, map[string]any{"token": token, "user": user})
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

func (h *Handler) logout(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.Logout(r.Context(), bearer(r)); err != nil {
		httpx.Error(w, 503, "could not revoke session")
		return
	}
	httpx.JSON(w, 200, map[string]bool{"ok": true})
}

// ---------- Middleware ----------

type ctxKey struct{}

func (h *Handler) RequireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		tok := bearer(r)

		if tok == "" {
			httpx.Error(w, 401, "unauthorized")
			return
		}

		u, err := h.svc.UserByToken(r.Context(), tok)
		if errors.Is(err, ErrUnauthorized) {
			httpx.Error(w, 401, "unauthorized")
			return
		}

		if err != nil {
			slog.Error("session lookup failed", "err", err)
			w.Header().Set("Retry-After", "5")
			httpx.Error(w, http.StatusServiceUnavailable, "session lookup unavailable")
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
