package media

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"

	"musicapp/internal/platform/httpx"
)

type Handler struct{ svc *Service }

func NewHandler(s *Service) *Handler { return &Handler{svc: s} }

// Caller mounts this inside an auth + admin group.
func (h *Handler) Routes(r chi.Router) {
	r.Post("/uploads", h.createUpload)
}

func (h *Handler) createUpload(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ContentType string `json:"content_type"`
		Size        int64  `json:"size"`
	}
	if httpx.Decode(r, &in) != nil {
		httpx.Error(w, 400, "bad request")
		return
	}

	t, err := h.svc.CreateUpload(r.Context(), in.ContentType, in.Size)
	switch {
	case err == nil:
		httpx.JSON(w, 201, t)
	case errors.Is(err, ErrBadType):
		httpx.Error(w, 415, "unsupported audio type")
	case errors.Is(err, ErrBadSize):
		httpx.Error(w, 400, "invalid file size (max 200 MB)")
	default:
		slog.Error("create upload", "err", err)
		httpx.Error(w, 500, "internal error")
	}
}
