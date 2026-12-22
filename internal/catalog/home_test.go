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

	"musicapp/internal/analytics"
	"musicapp/internal/auth"
	"musicapp/internal/catalog"
	"musicapp/internal/platform/cache"
	storedb "musicapp/internal/platform/mysqlstore"
	"musicapp/internal/playlists"
)

func TestHomeFeed(t *testing.T) {
	url, redis := os.Getenv("HOME_TEST_DATABASE_URL"), os.Getenv("TEST_REDIS_URL")
	if url == "" || redis == "" {
		t.Skip("requires fresh migrated MySQL and disposable Redis")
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
	store, err := cache.Open(ctx, redis)
	check(err)
	defer store.Client.Close()
	store.Prefix = "test:" + rand.Text() + ":"
	svc := auth.NewService(db, nil, "test")
	login := func() (string, int64) {
		email := rand.Text() + "@example.org"
		token, u, err := svc.LoginWithProvider(ctx, "email", email, email, true, "", "test")
		check(err)
		return token, u.ID
	}
	me, viewer := login()
	other, listener := login()
	router := chi.NewRouter()
	router.Use(auth.NewHandler(svc, nil).RequireAuth)
	catalog.New(db).WithCache(store).Routes(router)
	analytics.Handler{DB: db, Cache: store}.Routes(router)
	playlists.Handler{DB: db}.Routes(router)
	request := func(token, path, body string, status int) string {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "POST"
		}
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		data := rec.Body.String()
		if rec.Code != status || strings.Contains(data, "Secret") || strings.Contains(data, "original_key") {
			t.Fatalf("%s: got %d want %d: %s", path, rec.Code, status, data)
		}
		return data
	}
	get := func(path string) string { t.Helper(); return request(me, path, "", 200) }
	exec := func(q string, args ...any) { t.Helper(); _, err := db.Exec(ctx, q, args...); check(err) }
	var genre, mood int64
	check(db.QueryRow(ctx, "SELECT (SELECT id FROM genres WHERE name='Pop'),(SELECT id FROM moods WHERE name='Chill')").Scan(&genre, &mood))
	genres := fmt.Sprintf("/genres/%d/tracks", genre)
	moods := fmt.Sprintf("/moods/%d/tracks", mood)
	for _, path := range []string{"/home", "/me/top-artists", "/me/top-tracks", "/albums/popular", "/artists/popular", "/tracks/trending", genres, moods, "/playlists/featured"} {
		request("", path, "", 401)
		request(me, path+"?offset=-1", "", 400)
		if path != "/home" && strings.TrimSpace(get(path)) != "[]" {
			t.Fatal("expected empty list", path)
		}
	}
	for _, path := range []string{"/home?country=KHM", "/tracks/trending?country=", "/tracks/trending?country=kh&country=US"} {
		request(me, path, "", 400)
	}
	request(me, "/genres/0/tracks", "", 404)
	request(me, "/moods/0/tracks", "", 404)
	exec("INSERT INTO artists(id,name) VALUES(10,'Band'),(11,'Solo'),(12,'Following')")
	exec("INSERT INTO albums(id,artist_id,title,published_at) VALUES(20,10,'First',now(6)),(21,11,'Second',now(6))")
	exec(`INSERT INTO tracks(id,album_id,title,original_key,status,visibility,published_at,duration_sec,hls_manifest_key,country_code) VALUES
 (30,20,'One','a','ready','public',now(6),60,'a','US'),
 (31,21,'Two','b','ready','public',now(6),60,'b','KH'),
 (32,20,'Secret','c','ready','private',now(6),60,'c','KH')`)
	exec("INSERT INTO track_artists(track_id,artist_id) VALUES(30,10),(31,11),(32,10)")
	exec("INSERT INTO artist_follows(user_id,artist_id) VALUES($1,12)", viewer)
	exec("INSERT INTO liked_tracks(user_id,track_id) VALUES($1,30)", viewer)
	exec("INSERT INTO track_genres VALUES(30,$1),(32,$1)", genre)
	exec("INSERT INTO track_moods VALUES(31,$1),(32,$1)", mood)
	exec("INSERT INTO playlists(id,user_id,name,is_public) VALUES(40,$1,'Collection',true),(41,$1,'Secret',false),(42,$1,'Empty',true)", viewer)
	exec("INSERT INTO playlist_tracks(playlist_id,track_id,position) VALUES(40,30,0),(40,32,1),(41,31,0),(42,32,0)")
	exec("INSERT INTO featured_playlists VALUES(40,1),(41,0),(42,2)")
	exec(`INSERT INTO plays(user_id,track_id,played_at,country_code) VALUES
 ($1,30,now(6)-INTERVAL 2 day,'US'),($1,32,now(6),'US'),($2,30,now(6),NULL)`, viewer, listener)
	request(me, "/plays", `{"track_id":30,"seconds_listened":35,"country_code":"bad"}`, 400)
	request(me, "/plays", `{"track_id":30,"seconds_listened":35,"country_code":"kh"}`, 200)
	request(other, "/plays", `{"track_id":31,"seconds_listened":35,"country_code":"US"}`, 200)
	type item struct {
		ID, Plays int
		Liked     bool `json:"is_liked"`
		Count     int  `json:"track_count"`
	}
	for path, want := range map[string][]int{
		"/me/top-artists": {10, 12}, "/me/top-tracks": {30}, "/artists/popular": {10, 11}, "/albums/popular": {20, 21},
		"/tracks/trending?country=KH": {30}, "/tracks/trending?country=us": {31}, "/tracks/trending": {30, 31},
		"/tracks/trending?country=JP": {}, genres: {30}, moods: {31}, "/playlists/featured": {40}, "/albums/popular?limit=1&offset=1": {21},
	} {
		var got []item
		check(json.Unmarshal([]byte(get(path)), &got))
		if len(got) != len(want) {
			t.Fatal(path, got)
		}
		for i, id := range want {
			if got[i].ID != id {
				t.Fatal(path, got)
			}
		}
	}
	type feed struct {
		Sections []struct {
			Key   string
			Items []item
		}
		Next *int `json:"next_offset"`
	}
	home := func(token, path string) feed {
		t.Helper()
		var f feed
		check(json.Unmarshal([]byte(request(token, path, "", 200)), &f))
		return f
	}
	f := home(me, "/home?country=KH")
	if len(f.Sections) != 10 || f.Next != nil {
		t.Fatal(f)
	}
	byKey := map[string][]item{}
	for _, s := range f.Sections {
		byKey[s.Key] = s.Items
	}
	if byKey["top_tracks"][0].Plays != 2 || !byKey["recently_played"][0].Liked || byKey["popular_artists"][0].Plays != 3 ||
		byKey["featured_playlists"][0].Count != 1 || len(byKey["trending"]) != 1 || byKey["trending"][0].Plays != 1 || byKey["trending"][0].ID != 30 {
		t.Fatal(byKey)
	}
	first := home(other, "/home?limit=4")
	if first.Next == nil || *first.Next != 4 || first.Sections[3].Items[0].ID != 31 {
		t.Fatal(first)
	}
	second := home(other, "/home?offset=4&country=KH")
	if len(second.Sections) != 6 || second.Sections[0].Items[0].Liked {
		t.Fatal(second)
	}
	if len(home(me, "/home?offset=999").Sections) != 0 {
		t.Fatal("bad final page")
	}
	exec("UPDATE playlists SET is_public=false WHERE id=40")
	exec("UPDATE tracks SET visibility='private' WHERE id=30")
	if strings.TrimSpace(get("/playlists/featured")) != "[]" || strings.TrimSpace(get("/tracks/trending?country=KH")) != "[]" || strings.Contains(get("/home"), "One") {
		t.Fatal("stale feed")
	}
}
