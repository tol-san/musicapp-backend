package catalog_test

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"musicapp/internal/analytics"
	"musicapp/internal/auth"
	"musicapp/internal/catalog"
	storedb "musicapp/internal/platform/mysqlstore"
	"musicapp/internal/platform/storage"
)

func TestCreator(t *testing.T) {
	url, endpoint := os.Getenv("CREATOR_TEST_DATABASE_URL"), os.Getenv("MEDIA_TEST_ENDPOINT")
	if url == "" || endpoint == "" {
		t.Skip("requires disposable migrated database and S3 storage")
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
	store, err := storage.New(ctx, storage.Config{Endpoint: endpoint, AccessKey: "localtest", SecretKey: "localtestonly", Region: "us-east-1"})
	check(err)
	const bucket = "creator-art"
	check(store.EnsureBucket(ctx, bucket))
	authSvc := auth.NewService(db, nil, "test")
	login := func() (string, int64) {
		email := rand.Text() + "@example.org"
		token, u, err := authSvc.LoginWithProvider(ctx, "email", email, email, true, "", "test")
		check(err)
		return token, u.ID
	}
	a, uid := login()
	b, listener := login()
	router := chi.NewRouter()
	router.Use(auth.NewHandler(authSvc, nil).RequireAuth)
	catalog.New(db).WithArtwork(store, bucket, "https://media.example").Routes(router)
	analytics.Handler{DB: db}.Routes(router)
	call := func(token, method, path, body string, status int) string {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != status {
			t.Fatalf("%s %s got %d want %d: %s", method, path, rec.Code, status, rec.Body.String())
		}
		return rec.Body.String()
	}
	var artist catalog.Artist
	check(json.Unmarshal([]byte(call(a, "POST", "/artists", fmt.Sprintf(`{"name":"Original","username":"%s"}`, rand.Text()), 201)), &artist))
	call(a, "PATCH", "/me/artist", `{"username":"?"}`, 400)
	call(a, "PATCH", "/me/artist", `{"name":"New","bio":"Hello"}`, 200)
	call(b, "GET", "/me/analytics", "", 404)
	call(b, "POST", "/artists", fmt.Sprintf(`{"name":"Other","username":"%s"}`, rand.Text()), 201)
	album := func(tok string) string {
		var al catalog.Album
		check(json.Unmarshal([]byte(call(tok, "POST", "/albums", `{"title":"Debut"}`, 201)), &al))
		return fmt.Sprint(al.ID)
	}
	aid, other := album(a), album(b)
	path := "/albums/" + aid
	call(b, "PATCH", path, `{"title":"invalid"}`, 404)
	call(a, "PATCH", path, `{"release_date":"bad"}`, 400)
	call(a, "PATCH", path, `{"title":"First","release_date":"2026-01-01"}`, 200)
	var buf bytes.Buffer
	check(png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 8, 8))))
	call(a, "PUT", "/me/avatar", "bad", 415)
	call(a, "PUT", "/me/artist/image", "bad", 415)
	call(b, "PUT", path+"/cover", buf.String(), 404)
	for _, route := range []string{"/me/artist/image", path + "/cover", "/me/avatar"} {
		var result map[string]string
		check(json.Unmarshal([]byte(call(a, "PUT", route, buf.String(), 200)), &result))
		if len(result) != 1 {
			t.Fatal(result)
		}
		for _, link := range result {
			key := strings.TrimPrefix(link, "https://media.example/")
			data, err := store.Download(ctx, bucket, key)
			check(err)
			_, err = jpeg.Decode(bytes.NewReader(data))
			check(err)
		}
	}
	var avatar, artistImage string
	check(db.QueryRow(ctx, "SELECT u.avatar_url,a.image_url FROM users u JOIN artists a ON a.owner_id=u.id WHERE u.id=$1", uid).Scan(&avatar, &artistImage))
	if avatar == "" || avatar == artistImage {
		t.Fatal("listener and artist images must be separate")
	}
	call(b, "DELETE", "/me/avatar", "", 200)
	call(a, "DELETE", "/me/avatar", "", 200)
	call(a, "DELETE", "/me/avatar", "", 200)
	var removed bool
	check(db.QueryRow(ctx, "SELECT avatar_url IS NULL FROM users WHERE id=$1", uid).Scan(&removed))
	if !removed || !strings.Contains(call(a, "GET", "/me/artist", "", 200), artistImage) {
		t.Fatal("avatar removal affected artist profile")
	}
	for _, route := range []string{"/me/artist", "/me/albums", "/artists/" + fmt.Sprint(artist.ID)} {
		if !strings.Contains(call(a, "GET", route, "", 200), "/artwork/") {
			t.Fatal("missing image", route)
		}
	}
	var tid int64
	check(db.InsertID(ctx, "INSERT INTO tracks(owner_id,title,original_key) VALUES($1,'Demo',$2)", uid, rand.Text()).Scan(&tid))
	track := fmt.Sprintf("/tracks/%d", tid)
	call(b, "PUT", track+"/cover", buf.String(), 404)
	call(a, "PUT", track+"/cover", buf.String(), 200)
	call(b, "PATCH", track, `{"title":"bad"}`, 404)
	call(a, "PATCH", track, `{"album_id":`+other+`}`, 404)
	call(a, "PATCH", track, `{"status":"ready"}`, 400)
	call(a, "PATCH", track, `{"title":"Song","album_id":`+aid+`,"track_number":2}`, 200)
	_, err = db.Exec(ctx, `INSERT INTO plays(user_id,track_id,seconds_listened,played_at) VALUES($1,$2,40,now(6)),($1,$2,30,now(6)-INTERVAL 2 hour),($1,$2,50,now(6)-INTERVAL 40 day)`, listener, tid)
	check(err)
	_, err = db.Exec(ctx, "INSERT INTO liked_tracks(user_id,track_id) VALUES($1,$2)", listener, tid)
	check(err)
	_, err = db.Exec(ctx, "INSERT INTO artist_follows(user_id,artist_id) VALUES($1,$2)", listener, artist.ID)
	check(err)
	stats := call(a, "GET", "/me/analytics", "", 200)
	for _, field := range []string{`"plays":2`, `"followers":1`, `"likes":1`, `"unique_listeners":1`, `"seconds_listened":70`} {
		if !strings.Contains(stats, field) {
			t.Fatal(stats)
		}
	}
	if strings.Contains(call(b, "GET", "/me/analytics", "", 200), "Song") {
		t.Fatal("analytics leak")
	}
	call(a, "GET", "/me/analytics?days=0", "", 400)
	call(b, "DELETE", path, "", 404)
	call(a, "DELETE", path, "", 204)
	detail := call(a, "GET", track, "", 200)
	if !strings.Contains(detail, `"album_id":null`) || !strings.Contains(detail, `"track_number":null`) {
		t.Fatal(detail)
	}
}
