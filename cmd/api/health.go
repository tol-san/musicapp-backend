package main

import (
	"context"
	"net/http"
	"strings"
	"time"

	"musicapp/internal/catalog"
	"musicapp/internal/platform/cache"
	"musicapp/internal/platform/httpx"
	db "musicapp/internal/platform/mysqlstore"
	"musicapp/internal/search"
)

// The public readiness endpoint only reports whether required dependencies
// respond. Detailed counters and optional search status require admin access.
type health struct {
	pool    *db.Pool
	shared  *cache.Store
	search  *search.Service
	catalog *catalog.Service
}

func (h health) required(ctx context.Context) (bool, bool) {
	var one int
	sqlOK := h.pool.QueryRow(ctx, "SELECT 1").Scan(&one) == nil
	redisOK := h.shared.Client.Ping(ctx).Err() == nil
	return sqlOK, redisOK
}

func (h health) ready(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	w.Header().Set("Cache-Control", "no-store")
	if sqlOK, redisOK := h.required(ctx); !sqlOK || !redisOK {
		http.Error(w, "unavailable", 503)
		return
	}
	w.Write([]byte("ok"))
}

func (h health) details(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	sqlOK, redisOK := h.required(ctx)
	info := map[string]string{}
	if redisOK {
		report, err := h.shared.Client.Info(ctx, "memory", "stats", "errorstats").Result()
		if err == nil {
			for line := range strings.SplitSeq(report, "\r\n") {
				k, v, _ := strings.Cut(line, ":")
				switch k {
				case "used_memory", "maxmemory", "evicted_keys", "errorstat_OOM", "rejected_connections":
					info[k] = v
				}
			}
		}
	}
	httpx.JSON(w, 200, map[string]any{"mysql": sqlOK, "redis": redisOK, "redis_stats": info,
		"search": h.search.Status(ctx), "rankings": h.catalog.RankingStats()})
}
