package main

import (
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"musicapp/internal/catalog"
	"musicapp/internal/platform/cache"
	db "musicapp/internal/platform/mysqlstore"
	"musicapp/internal/search"
)

func TestDependencyHealth(t *testing.T) {
	dsn, raw := os.Getenv("ACTIVITY_TEST_DATABASE_URL"), os.Getenv("TEST_REDIS_URL")
	if dsn == "" || raw == "" {
		t.Skip("needs disposable MySQL and Redis")
	}
	pool, err := db.Connect(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	shared, err := cache.Open(t.Context(), raw)
	if err != nil {
		t.Fatal(err)
	}
	defer shared.Client.Close()
	h := health{pool, shared, search.NewService(pool), catalog.New(pool)}
	req := httptest.NewRequest("GET", "/ready", nil)
	w := httptest.NewRecorder()
	h.ready(w, req)
	if w.Code != 200 || w.Body.String() != "ok" {
		t.Fatal(w.Code, w.Body.String())
	}
	details := httptest.NewRecorder()
	h.details(details, req)
	for _, want := range []string{`"mysql":true`, `"redis":true`, `"used_memory"`, `"configured":false`} {
		if !strings.Contains(details.Body.String(), want) {
			t.Fatal(details.Body.String())
		}
	}
	shared.Client.Close()
	w = httptest.NewRecorder()
	h.ready(w, req)
	if w.Code != 503 || strings.Contains(w.Body.String(), "redis") {
		t.Fatal(w.Code, w.Body.String())
	}
}
