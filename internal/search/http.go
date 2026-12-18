package search

import (
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"musicapp/internal/platform/httpx"
)

// Handler exposes HTTP endpoints for catalog search.
type Handler struct{ svc *Service }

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
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if len([]rune(q)) < 2 || len(q) > 100 {
		httpx.Error(w, 400, "q must be 2-100 characters")
		return
	}
	limit := 20
	if v, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && v > 0 && v <= 50 {
		limit = v
	}

	res, err := h.svc.Search(r.Context(), q, limit)
	if err != nil {
		slog.Error("search", "err", err)
		httpx.Error(w, 500, "internal error")
		return
	}
	httpx.JSON(w, 200, res)
}
