package analytics

import (
	"encoding/json"
	"log/slog"
	"net/http"

	"musicapp/internal/auth"
	"musicapp/internal/platform/httpx"
	storedb "musicapp/internal/platform/mysqlstore"
	"musicapp/internal/trackinfo"
)

func (h Handler) history(recent bool) http.HandlerFunc {
	query := trackinfo.History
	if recent {
		query = trackinfo.Recent
	}
	return func(w http.ResponseWriter, r *http.Request) {
		limit, offset, ok := httpx.Page(w, r)
		if !ok {
			return
		}
		rows, err := h.DB.Query(r.Context(), query, auth.UserFrom(r.Context()).ID, limit, offset)
		var items []json.RawMessage
		if err == nil {
			items, err = storedb.CollectRows(rows, storedb.RowTo[json.RawMessage])
		}
		if err != nil {
			slog.Error("listening history", "err", err)
			httpx.Error(w, 500, "internal error")
			return
		}
		w.Header().Set("Cache-Control", "private, no-store")
		httpx.JSON(w, 200, items)
	}
}
