package catalog_test

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"musicapp/internal/auth"
	"musicapp/internal/catalog"
	"musicapp/internal/platform/cache"
	storedb "musicapp/internal/platform/mysqlstore"
	"musicapp/internal/search"
)

func TestListenerCatalog(t *testing.T) {
	url := os.Getenv("CATALOG_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("requires a disposable MySQL database migrated through 14")
	}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	ctx := t.Context()
	db, err := storedb.Connect(ctx, url)
	check(err)
	defer db.Close()
	svc := auth.NewService(db, nil, "test")
	login := func() (string, int64) {
		email := rand.Text() + "@example.org"
		tok, u, err := svc.LoginWithProvider(ctx, "email", email, email, true, "", "test")
		check(err)
		return tok, u.ID
	}
	a, viewer := login()
	b, otherViewer := login()
	router := chi.NewRouter()
	guard := auth.NewHandler(svc, nil).RequireAuth

	cat := catalog.New(db)
	if redis := os.Getenv("TEST_REDIS_URL"); redis != "" {
		store, err := cache.Open(ctx, redis)
		check(err)
		defer store.Client.Close()
		store.Prefix = "test:" + rand.Text() + ":"
		cat.WithCache(store)
	}
	router.Group(func(r chi.Router) { r.Use(guard); cat.Routes(r) })
	search.NewHandler(search.NewService(db)).Routes(router, guard)
	call := func(tok, method, path, body string, status int) string {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		data := rec.Body.String()
		if rec.Code != status || strings.Contains(data, "original_key") || strings.Contains(data, "hls_manifest_key") || strings.Contains(data, "HiddenSong") {
			t.Fatalf("%s %s: got %d want %d: %s", method, path, rec.Code, status, data)
		}
		return data
	}
	exec := func(q string, args ...any) { t.Helper(); _, err := db.Exec(ctx, q, args...); check(err) }
	insert := func(q string, args ...any) int64 {
		t.Helper()
		var id int64
		check(db.InsertID(ctx, q, args...).Scan(&id))
		return id
	}
	artist := insert("INSERT INTO artists(name) VALUES('Example')")
	album := insert("INSERT INTO albums(published_at,artist_id,title,cover_url,release_date) VALUES(now(6),$1,'Debut','cover.jpg','2026-01-02')", artist)
	song := func(name, visibility string, no int) int64 {
		id := insert(`INSERT INTO tracks(title,visibility,track_number,album_id,original_key,hls_manifest_key,
 status,duration_sec,published_at,language_code,is_explicit) VALUES($1,$2,$3,$4,$5,'manifest','ready',60,now(6),'km',false)`, name, visibility, no, album, rand.Text())
		exec("INSERT INTO track_artists(track_id,artist_id) VALUES($1,$2)", id, artist)
		return id
	}
	x := song("SongAlpha", "public", 2)
	y := song("SongBeta", "public", 1)
	z := song("HiddenSong", "private", 3)
	exec("INSERT INTO track_genres SELECT $1,id FROM genres WHERE name='Pop'", x)
	exec("INSERT INTO track_moods SELECT $1,id FROM moods WHERE name='Chill'", x)
	exec("INSERT INTO track_lyrics(track_id,lyrics) VALUES($1,'Example lyric'),($2,'Secret')", x, z)
	exec("INSERT INTO plays(user_id,track_id,seconds_listened) VALUES($1,$2,40)", viewer, x)
	exec("INSERT INTO liked_tracks(user_id,track_id) VALUES($1,$2)", viewer, x)
	songPath := fmt.Sprintf("/tracks/%d", x)
	private := fmt.Sprintf("/tracks/%d", z)
	albumPath := fmt.Sprintf("/albums/%d", album)
	artistPath := fmt.Sprintf("/artists/%d", artist)
	get := func(path string) string { t.Helper(); return call(a, "GET", path, "", 200) }
	for _, p := range []string{"/tracks", "/albums", albumPath, "/artists", artistPath + "/albums", artistPath + "/top-tracks", "/genres", "/moods", songPath + "/lyrics", songPath + "/similar", "/me/playback"} {
		call("", "GET", p, "", 401)
	}
	call("", "PUT", "/me/playback", "{}", 401)
	for _, p := range []string{"/tracks", "/albums", "/artists", artistPath + "/albums", artistPath + "/top-tracks", songPath + "/similar"} {
		call(a, "GET", p+"?limit=0", "", 400)
	}
	for _, p := range []string{private, private + "/lyrics", private + "/similar", fmt.Sprintf("/tracks/%d/lyrics", y), "/albums/0", "/artists/0/top-tracks", "/artists/0/albums", "/me/playback"} {
		call(a, "GET", p, "", 404)
	}
	for p, expected := range map[string]string{
		"/artists":                         "Example",
		"/albums":                          "Debut",
		artistPath + "/albums":             "Debut",
		"/genres":                          "Pop",
		"/moods":                           "Chill",
		songPath + "/lyrics":               "Example lyric",
		songPath + "/similar":              "SongBeta",
		artistPath + "/top-tracks?limit=1": "SongAlpha",
		"/tracks?limit=1":                  "SongBeta",
		"/tracks?limit=1&offset=1":         "SongAlpha",
	} {
		if body := get(p); !strings.Contains(body, expected) {
			t.Fatal(p, body)
		}
	}
	if strings.Contains(get(songPath+"/similar"), "SongAlpha") {
		t.Fatal("self recommendation")
	}
	var detail struct{ Tracks []struct{ ID int64 } }
	check(json.Unmarshal([]byte(get(albumPath)), &detail))
	if len(detail.Tracks) != 2 || detail.Tracks[0].ID != y || detail.Tracks[1].ID != x {
		t.Fatal(detail)
	}
	for _, p := range []string{songPath, "/tracks", "/tracks/new-releases", "/tracks/top", "/tracks/trending", artistPath, artistPath + "/top-tracks", albumPath, "/search?q=SongAlpha"} {
		body := get(p)
		for _, field := range []string{`"cover_url":"cover.jpg"`, `"artist_details":[{`, `"album":{`, `"genres":[{`, `"moods":[{`, `"language_code":"km"`, `"release_date":"2026-01-02"`, `"duration_sec":60`, `"is_explicit":false`, `"is_liked":true`} {
			if !strings.Contains(body, field) {
				t.Fatal(p, field, body)
			}
		}
		if strings.Contains(call(b, "GET", p, "", 200), `"is_liked":true`) {
			t.Fatal("like leaked", p)
		}
	}
	// Repeat plays count once. Old plays and private tracks do not add listeners.
	exec("INSERT INTO plays(user_id,track_id,played_at,seconds_listened) VALUES($1,$2,now(6),40),($3,$2,now(6)-INTERVAL 29 DAY,40),($3,$4,now(6),40)", viewer, x, otherViewer, z)
	var profile struct {
		Listeners int `json:"monthly_listeners"`
		Songs     int `json:"track_count"`
		Albums    int `json:"album_count"`
		FirstYear int `json:"first_release_year"`
	}
	check(json.Unmarshal([]byte(get(artistPath)), &profile))
	if profile.Listeners != 1 || profile.Songs != 2 || profile.Albums != 1 || profile.FirstYear == 0 {
		t.Fatalf("unexpected artist statistics: %+v", profile)
	}
	save := func(id int64, fields string, status int) {
		t.Helper()
		call(a, "PUT", "/me/playback", fmt.Sprintf(`{"track_id":%d,%s}`, id, fields), status)
	}
	save(x, `"position_ms":5000,"shuffle_enabled":true,"repeat_mode":"all"`, 204)
	save(x, `"position_ms":12345`, 204)
	save(z, `"position_ms":0`, 404)
	for _, fields := range []string{`"position_ms":-1`, `"position_ms":60001`, `"position_ms":1,"repeat_mode":"bad"`, `"shuffle_enabled":false`, `"position_ms":0,"user_id":1`} {
		save(x, fields, 400)
	}
	call(b, "GET", "/me/playback", "", 404)
	state := get("/me/playback")
	for _, want := range []string{`"position_ms":12345`, `"shuffle_enabled":true`, `"repeat_mode":"all"`, `"is_liked":true`} {
		if !strings.Contains(state, want) {
			t.Fatal(state)
		}
	}
	exec("UPDATE tracks SET visibility='private' WHERE album_id=$1", album)
	for _, p := range []string{"/me/playback", albumPath, songPath + "/similar", songPath + "/lyrics"} {
		call(a, "GET", p, "", 404)
	}
	for _, p := range []string{"/tracks/top", artistPath, "/tracks", "/albums"} {
		if strings.Contains(get(p), "SongAlpha") {
			t.Fatal("stale private song", p)
		}
	}
}
