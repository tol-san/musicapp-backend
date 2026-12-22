package media

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"musicapp/internal/auth"
	"musicapp/internal/platform/cache"
	"musicapp/internal/platform/httpx"
	storedb "musicapp/internal/platform/mysqlstore"
)

type Handler struct {
	svc    *Service
	signer Signer
	cache  *cache.Store
}

func NewHandler(s *Service, signer Signer) *Handler { return &Handler{svc: s, signer: signer} }

func (h *Handler) WithCache(c *cache.Store) *Handler { h.cache = c; return h }

// All routes must be mounted behind RequireAuth.
func (h *Handler) Routes(r chi.Router) {
	r.Post("/uploads", h.createUpload)
	r.Delete("/uploads/{id}", h.cancelUpload)
	r.Post("/tracks/{id}/retry", h.retryTrack)
	r.Post("/tracks", h.createTrack)
	r.Get("/tracks/{id}/stream", h.stream)
}

func result(w http.ResponseWriter, status int, data any, err error) {
	switch {
	case err == nil:
		w.Header().Set("Cache-Control", "private, no-store")
		httpx.JSON(w, status, data)
	case errors.Is(err, ErrBadType):
		httpx.Error(w, 415, err.Error())
	case errors.Is(err, ErrCreator):
		httpx.Error(w, 403, err.Error())
	case errors.Is(err, ErrRetry):
		httpx.Error(w, 409, err.Error())
	case errors.Is(err, ErrQuota):
		httpx.Error(w, 429, err.Error())
	case errors.Is(err, ErrBadSize), errors.Is(err, ErrMetadata):
		httpx.Error(w, 400, err.Error())
	case errors.Is(err, ErrNoObject), errors.Is(err, ErrBadRef):
		httpx.Error(w, 422, err.Error())
	case errors.Is(err, ErrTicket), errors.Is(err, storedb.ErrNoRows):
		httpx.Error(w, 404, "not found")
	default:
		slog.Error("media", "err", err)
		httpx.Error(w, 500, "internal error")
	}
}

func (h *Handler) createUpload(w http.ResponseWriter, r *http.Request) {
	if !h.cache.Allow(w, r, "upload", strconv.FormatInt(auth.UserFrom(r.Context()).ID, 10), 10, time.Minute) {
		return
	}
	var in struct {
		ContentType string `json:"content_type"`
		Size        int64  `json:"size"`
	}
	if httpx.Decode(r, &in) != nil {
		httpx.Error(w, 400, "bad request")
		return
	}
	t, err := h.svc.CreateUpload(r.Context(), auth.UserFrom(r.Context()).ID, in.ContentType, in.Size)
	result(w, 201, t, err)
}

func (h *Handler) createTrack(w http.ResponseWriter, r *http.Request) {
	var in CreateTrackInput
	if httpx.Decode(r, &in) != nil {
		httpx.Error(w, 400, "bad request")
		return
	}
	viewer := auth.UserFrom(r.Context()).ID
	t, err := h.svc.CreateTrack(r.Context(), viewer, in)
	if err != nil {
		result(w, 0, nil, err)
		return
	}
	data, err := h.svc.catalog.TrackCard(r.Context(), viewer, t.ID)
	result(w, 201, data, err)
}

func (h *Handler) stream(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		httpx.Error(w, 400, "invalid track id")
		return
	}
	t, err := h.svc.catalog.Track(r.Context(), auth.UserFrom(r.Context()).ID, id)
	if err != nil {
		result(w, 0, nil, err)
		return
	}
	if t.Status != "ready" {
		httpx.Error(w, 409, "track not ready")
		return
	}
	if !h.signer.Enabled() {
		httpx.Error(w, 503, "streaming not configured")
		return
	}
	result(w, 200, h.signer.Sign(id), nil)
}

func (h *Handler) cancelUpload(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.CancelUpload(r.Context(), auth.UserFrom(r.Context()).ID, chi.URLParam(r, "id")); err != nil {
		result(w, 0, nil, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) retryTrack(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		httpx.Error(w, 400, "invalid track id")
		return
	}
	uid := auth.UserFrom(r.Context()).ID
	if !h.cache.Allow(w, r, "retry-track", strconv.FormatInt(uid, 10), 10, time.Minute) {
		return
	}
	if err := h.svc.RetryTrack(r.Context(), uid, id); err != nil {
		result(w, 0, nil, err)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}
