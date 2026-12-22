package search

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	storedb "musicapp/internal/platform/mysqlstore"
)

// Use a dedicated, empty MySQL database and a disposable Meilisearch instance.
// Full reconciliation owns the three indexes on this test instance.
func TestSearchIntegration(t *testing.T) {
	dsn, endpoint := os.Getenv("SEARCH_TEST_DATABASE_URL"), os.Getenv("TEST_MEILI_URL")
	if dsn == "" || endpoint == "" {
		t.Skip("requires isolated MySQL and Meilisearch")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := storedb.Connect(ctx, dsn)
	check(err)
	defer db.Close()
	exec := func(q string) { t.Helper(); _, err := db.Exec(ctx, q); check(err) }
	m := &meili{url: endpoint, key: os.Getenv("TEST_MEILI_KEY")}
	check(m.sync(ctx, db))
	s := NewService(db)
	s.meili = m
	exec("INSERT INTO artists(id,name) VALUES(101,'Morning Star')")
	exec("INSERT INTO albums(id,artist_id,title,published_at) VALUES(102,101,'Autumn',now(6)), (103,101,'Empty Album',now(6))")
	exec(`INSERT INTO tracks(id,album_id,title,visibility,published_at,status,duration_sec,original_key,hls_manifest_key) VALUES
    (104,102,'ស្នេហា','public',now(6),'ready',100,'key1','master.m3u8'),
    (105,102,'ស្នេហា Sky','public',now(6),'ready',100,'key2','master.m3u8')`)
	exec("INSERT INTO track_artists(track_id,artist_id) VALUES(104,101),(105,101)")
	drain := func() { t.Helper(); _, err := m.drain(ctx, db); check(err) }
	count := func(want int) {
		t.Helper()
		var n int
		check(db.QueryRow(ctx, "SELECT COUNT(*) FROM search_changes").Scan(&n))
		if n != want {
			t.Fatalf("pending %d want %d", n, want)
		}
	}
	// Failed tasks must leave work pending.
	broken := &meili{url: endpoint, client: http.Client{Transport: testTransport{http.NotFoundHandler()}}}
	if _, err := broken.drain(ctx, db); err == nil {
		t.Fatal("failed batch acknowledged")
	}
	count(5)
	drain()
	count(0)
	query := func(q string, offset, limit, tracks, albums int) {
		t.Helper()
		old := s.lookupFailures.Load()
		r, err := s.searchPage(ctx, q, limit, offset)
		check(err)
		if len(r.Tracks) != tracks || len(r.Albums) != albums || s.lookupFailures.Load() != old {
			t.Fatalf("query %q: %d tracks, %d albums, %d lookup failures", q, len(r.Tracks), len(r.Albums), s.lookupFailures.Load())
		}
	}
	for _, ready := range []bool{false, true} {
		m.ready.Store(ready)
		query("ស្នេហា", 0, 1, 1, 0)
		query("ស្នេហា", 1, 1, 1, 0)
		query("ស្នេហា", 2, 1, 0, 0)
		query("Morning", 0, 10, 2, 1)
		query("Empty", 0, 10, 0, 0)
	}
	exec("UPDATE artists SET name='Midnight' WHERE id=101")
	count(5)
	exec("UPDATE albums SET title='September' WHERE id=102")
	// An old acknowledgement cannot remove a newer revision.
	check(acknowledge(ctx, db, []change{{"tracks", 104, 1}}))
	count(5)
	drain()
	query("Midnight", 0, 10, 2, 1)
	query("September", 0, 10, 2, 1)
	exec("UPDATE tracks SET visibility='private' WHERE album_id=102")
	query("September", 0, 10, 0, 0) // even before the index is refreshed
	drain()
	ids, err := m.lookup(ctx, "September", 10, 0)
	check(err)
	if len(ids[0])+len(ids[2]) != 0 {
		t.Fatalf("unpublished documents left in index: %v", ids)
	}
	exec("UPDATE tracks SET visibility='public' WHERE id=104")
	drain()
	query("September", 0, 10, 1, 1)
	s.meili = broken
	broken.ready.Store(true)
	r, err := s.Search(ctx, "September", 10)
	check(err)
	if len(r.Tracks) != 1 || s.lookupFailures.Load() != 1 {
		t.Fatal("expected MySQL fallback")
	}
	// Verify Unicode validation and pagination on the real handler.
	h := NewHandler(s)
	for _, n := range []int{1, 34, 100, 101} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "/search?q="+url.QueryEscape(strings.Repeat("ក", n)), nil)
		h.search(w, req)
		want := 200
		if n < 2 || n > 100 {
			want = 400
		}
		if w.Code != want {
			t.Fatalf("length %d got %d", n, w.Code)
		}
	}
}
