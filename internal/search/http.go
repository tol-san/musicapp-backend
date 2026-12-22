package search

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"

	"musicapp/internal/auth"
	"musicapp/internal/platform/cache"
	"musicapp/internal/platform/httpx"
)

// Handler exposes HTTP endpoints for catalog search.
type Handler struct {
	svc   *Service
	cache *cache.Store
}

func (h *Handler) WithCache(c *cache.Store) *Handler { h.cache = c; return h }

// NewHandler creates a new search Handler.
func NewHandler(s *Service) *Handler { return &Handler{svc: s} }

// Routes registers GET /search protected by guard.
func (h *Handler) Routes(r chi.Router, guard func(http.Handler) http.Handler) {
	r.Group(func(r chi.Router) {
		r.Use(guard)
		r.Get("/search", h.search)
	})
}

func (h *Handler) search(w http.ResponseWriter, r *http.Request) {
	params := r.URL.Query()
	q := strings.TrimSpace(params.Get("q"))
	if n := utf8.RuneCountInString(q); !utf8.ValidString(q) || n < 2 || n > 100 || len(params["q"]) != 1 {
		httpx.Error(w, 400, "q must be 2-100 characters")
		return
	}
	limit, offset, ok := httpx.Page(w, r)
	if !ok {
		return
	}
	if limit > 50 || offset > 1000-limit || len(params["limit"]) > 1 || len(params["offset"]) > 1 {
		httpx.Error(w, 400, "limit must be 1-50 and offset plus limit must not exceed 1000")
		return
	}
	if !h.cache.Allow(w, r, "search", strconv.FormatInt(auth.UserFrom(r.Context()).ID, 10), 120, time.Minute) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	res, err := h.svc.searchPage(ctx, q, limit, offset)
	if err != nil {
		slog.Error("search", "err", err)
		httpx.Error(w, 503, "search temporarily unavailable")
		return
	}
	httpx.JSON(w, 200, res)
}
