package playlists

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/go-chi/chi/v5"

	"musicapp/internal/auth"
	"musicapp/internal/catalog"
	storedb "musicapp/internal/platform/mysqlstore"
)

func TestLibrary(t *testing.T) {
	url := os.Getenv("LIBRARY_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set LIBRARY_TEST_DATABASE_URL to a disposable migrated database")
	}
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := storedb.Connect(ctx, url)
	check(err)
	defer db.Close()
	svc := auth.NewService(db, nil, "test")
	login := func() string {
		email := rand.Text() + "@example.com"
		token, _, err := svc.LoginWithProvider(ctx, "email", email, email, true, "", "test")
		check(err)
		return token
	}
	a, b := login(), login()
	router := chi.NewRouter()
	router.Use(auth.NewHandler(svc, nil).RequireAuth)
	catalog.New(db).Routes(router)
	Handler{db}.Routes(router)
	call := func(tok, method, path, body string, want int) string {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+tok)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != want {
			t.Errorf("%s %s got %d want %d: %s", method, path, w.Code, want, w.Body.String())
		}
		return strings.TrimSpace(w.Body.String())
	}
	song := func() int64 {
		var id int64
		check(db.InsertID(ctx, `INSERT INTO tracks(title,duration_sec,status,original_key,hls_manifest_key,visibility,published_at)
 VALUES('Song',60,'ready',$1,'manifest','public',now(6))`, rand.Text()).Scan(&id))
		return id
	}
	x, y, z := song(), song(), song()
	call("", "GET", "/me/playlists", "", 401)
	call(a, "POST", "/playlists", `{"name":" "}`, 400)
	var p playlist
	check(json.Unmarshal([]byte(call(a, "POST", "/playlists", `{"name":" Road trip "}`, 201)), &p))
	if p.ID == 0 || p.Name != "Road trip" || p.Public {
		t.Fatal(p)
	}
	path := fmt.Sprintf("/playlists/%d", p.ID)
	tracks := path + "/tracks"
	if !strings.Contains(call(a, "GET", "/me/playlists", "", 200), "Road trip") || call(b, "GET", "/me/playlists", "", 200) != "[]" {
		t.Fatal("playlist ownership")
	}
	call(b, "GET", path, "", 404)
	call(a, "PATCH", path, `{"is_public":true,"name":"Favorites"}`, 200)
	if !strings.Contains(call(b, "GET", path, "", 200), "Favorites") {
		t.Fatal("public playlist")
	}
	call(b, "DELETE", path, "", 404)
	call(b, "PATCH", path, `{"name":"changed"}`, 404)
	body := func(id int64) string { return fmt.Sprintf(`{"track_id":%d}`, id) }
	call(b, "POST", tracks, body(x), 404)
	var wg sync.WaitGroup
	for _, id := range []int64{x, y, z} {
		wg.Go(func() { call(a, "POST", tracks, body(id), 204) })
	}
	wg.Wait()
	call(a, "POST", tracks, body(x), 409)
	sort := func(status int, ids ...int64) {
		data, err := json.Marshal(map[string]any{"track_ids": ids})
		check(err)
		call(a, "PUT", tracks+"/order", string(data), status)
	}
	expect := func(ids ...int64) {
		t.Helper()
		var detail struct {
			Tracks []struct {
				ID int64 `json:"id"`
			} `json:"tracks"`
		}
		check(json.Unmarshal([]byte(call(b, "GET", path, "", 200)), &detail))
		var got []int64
		for _, song := range detail.Tracks {
			got = append(got, song.ID)
		}
		if !slices.Equal(got, ids) {
			t.Fatalf("got %v want %v", got, ids)
		}
	}
	sort(204, z, x, y)
	sort(400, x, x, z)
	sort(400, x, y)
	sort(400, x, y, song())
	call(b, "PUT", tracks+"/order", `{"track_ids":[]}`, 404)
	expect(z, x, y)
	like := fmt.Sprintf("/tracks/%d/like", x)
	call(a, "POST", like, "", 204)
	call(a, "POST", like, "", 204)
	if call(b, "GET", "/me/liked-tracks", "", 200) != "[]" {
		t.Fatal("another user's likes")
	}
	visibility := func(v string) {
		_, err := db.Exec(ctx, "UPDATE tracks SET visibility=$1 WHERE id=$2", v, x)
		check(err)
	}
	visibility("private")
	call(b, "POST", like, "", 404)
	call(a, "POST", tracks, body(x), 404)
	if call(a, "GET", "/me/liked-tracks", "", 200) != "[]" {
		t.Fatal("private track visible")
	}
	expect(z, y)
	sort(204, y, z)
	visibility("public")
	expect(y, x, z)
	if strings.Count(call(a, "GET", "/me/liked-tracks", "", 200), "liked_at") != 1 {
		t.Fatal("likes should be unique")
	}
	call(a, "DELETE", like, "", 204)
	call(a, "DELETE", like, "", 204)
	if call(a, "GET", "/me/liked-tracks", "", 200) != "[]" {
		t.Fatal("unlike failed")
	}
	removePath := fmt.Sprintf("%s/%d", tracks, x)
	call(b, "DELETE", removePath, "", 404)
	call(a, "DELETE", removePath, "", 204)
	expect(y, z)
	call(a, "PATCH", path, `{"is_public":false}`, 200)
	call(b, "GET", path, "", 404)
	call(a, "DELETE", path, "", 204)
	call(a, "GET", path, "", 404)
	var n int
	check(db.QueryRow(ctx, "SELECT count(*) FROM playlist_tracks WHERE playlist_id=$1", p.ID).Scan(&n))
	if n != 0 {
		t.Fatal("playlist entries not deleted")
	}
}
