package analytics

import (
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"musicapp/internal/auth"
	"musicapp/internal/catalog"
	"musicapp/internal/media"
	"musicapp/internal/platform/cache"
	storedb "musicapp/internal/platform/mysqlstore"
	"musicapp/internal/search"
)

func TestRedisActivity(t *testing.T) {
	ctx := t.Context()
	dbURL, redisURL := os.Getenv("ACTIVITY_TEST_DATABASE_URL"), os.Getenv("TEST_REDIS_URL")
	if dbURL == "" || redisURL == "" {
		t.Skip("requires migrated disposable MySQL and Redis")
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := storedb.Connect(ctx, dbURL)
	must(err)
	defer db.Close()
	shared, err := cache.Open(ctx, redisURL)
	must(err)
	defer shared.Client.Close()
	shared.Prefix = "test:" + rand.Text() + ":"
	svc := auth.NewService(db, nil, "test").WithCache(shared)
	login := func() (string, int64) {
		email := rand.Text() + "@example.org"
		token, user, err := svc.LoginWithProvider(ctx, "email", email, email, true, "", "test")
		must(err)
		return token, user.ID
	}
	owner, uid := login()
	listener, lid := login()
	var artist, track int64
	title := rand.Text()
	must(db.InsertID(ctx, "INSERT INTO artists(owner_id,name,username) VALUES($1,'Example',$2)", uid, strings.ToLower(rand.Text())).Scan(&artist))
	must(db.InsertID(ctx, `INSERT INTO tracks(owner_id,title,status,visibility,published_at,rights_confirmed_at,duration_sec,original_key,hls_manifest_key)
 VALUES($1,$2,'ready','public',now(6),now(6),40,$2,'master.m3u8')`, uid, title).Scan(&track))
	_, err = db.Exec(ctx, "INSERT INTO track_artists(track_id,artist_id,role) VALUES($1,$2,'main')", track, artist)
	must(err)

	r := chi.NewRouter()
	ah := auth.NewHandler(svc, nil)
	ah.Routes(r)
	search.NewHandler(search.NewService(db)).WithCache(shared).Routes(r, ah.RequireAuth)
	h := Handler{DB: db, Cache: shared}
	r.Group(func(r chi.Router) {
		r.Use(ah.RequireAuth)
		h.Routes(r)
		catalog.New(db).WithCache(shared).Routes(r)
		media.NewHandler(nil, media.Signer{}).WithCache(shared).Routes(r)
	})
	request := func(token, method, path, body string, status int) string {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s: got %d want %d: %s", path, w.Code, status, w.Body.String())
		}
		if status == 429 && w.Header().Get("Retry-After") == "" {
			t.Fatalf("missing retry header %s", path)
		}
		return w.Body.String()
	}
	request(listener, "GET", "/me", "", 200)
	key := fmt.Sprintf("%ssession:%x", shared.Prefix, sha256.Sum256([]byte(listener)))
	// Simulate a positive session left in Redis by the previous API release.
	stale := fmt.Sprintf(`{"User":{"id":%d},"Expires":"2099-01-01T00:00:00Z"}`, lid)
	must(shared.Client.Set(ctx, key, stale, time.Minute).Err())

	data := fmt.Sprintf(`{"track_id":%d,"seconds_listened":19}`, track)
	request(listener, "POST", "/plays", data, 422)
	var wg sync.WaitGroup
	var counted atomic.Int64
	for range 16 {
		wg.Go(func() {
			ok, err := h.record(ctx, lid, track, 20, "")
			if err != nil {
				t.Error(err)
			}
			if ok {
				counted.Add(1)
			}
		})
	}
	wg.Wait()
	if counted.Load() != 1 {
		t.Fatalf("concurrent plays: %d", counted.Load())
	}
	playKey := fmt.Sprintf("%splay:%d:%d", shared.Prefix, lid, track)
	if shared.Client.Del(ctx, playKey).Val() != 1 {
		t.Fatal("no play cached")
	}
	data = fmt.Sprintf(`{"track_id":%d,"seconds_listened":20}`, track)
	if !strings.Contains(request(listener, "POST", "/plays", data, 200), "false") {
		t.Fatal("lost dedupe after eviction")
	}
	if !strings.Contains(request(owner, "POST", "/plays", data, 200), "true") {
		t.Fatal("second user not counted")
	}
	_, err = db.Exec(ctx, "UPDATE plays SET played_at=now(6)-INTERVAL 2 day WHERE user_id=$1", lid)
	must(err)
	shared.Client.Del(ctx, playKey)
	if !strings.Contains(request(listener, "POST", "/plays", data, 200), "true") {
		t.Fatal("new play window blocked")
	}
	pages := []string{"/tracks/top", "/tracks/trending", fmt.Sprintf("/artists/%d", artist)}
	for i, path := range pages {
		resp := request(listener, "GET", path, "", 200)
		if !strings.Contains(resp, title) {
			t.Fatal("missing track", path, resp)
		}
		if i < 2 && !strings.Contains(resp, fmt.Sprintf(`"plays":%d`, 3-i)) {
			t.Fatal("wrong ranking", resp)
		}
		if strings.TrimSpace(resp) != strings.TrimSpace(request(listener, "GET", path, "", 200)) {
			t.Fatal("cache response mismatch")
		}
	}
	if keys := shared.Client.Keys(ctx, shared.Prefix+"catalog:*").Val(); len(keys) != 4 {
		t.Fatal("catalog cache missing", keys)
	}
	report := fmt.Sprintf(`{"track_id":%d,"reason":"wrong artist"}`, track)
	request(listener, "POST", "/reports", report, 201)
	for range 4 {
		request(listener, "POST", "/reports", report, 409)
	}
	request(listener, "POST", "/reports", report, 429)
	request(owner, "POST", fmt.Sprintf("/tracks/%d/unpublish", track), "", 200)
	for _, path := range pages {
		if strings.Contains(request(listener, "GET", path, "", 200), title) {
			t.Fatalf("private track cached at %s", path)
		}
	}
	for range 10 {
		request(listener, "POST", "/uploads", "", 400)
		request("", "POST", "/auth/signup/start", "", 400)
	}
	request(listener, "POST", "/uploads", "", 429)
	request("", "POST", "/auth/signup/start", "", 429)
	for range 5 {
		request("", "POST", "/auth/email/start", `{"email":"Bad"}`, 400)
	}
	request("", "POST", "/auth/email/start", `{"email":" BAD "}`, 429)
	for range 120 {
		if !shared.Allow(httptest.NewRecorder(), httptest.NewRequest("GET", "/search", nil), "search", fmt.Sprint(lid), 120, time.Minute) {
			t.Fatal("early search rate limit")
		}
	}
	request(listener, "GET", "/search?q=example", "", 429)
	request(owner, "GET", "/search?q=example", "", 200)
	request(listener, "POST", "/auth/logout", "", 200)
	request(listener, "GET", "/me", "", 401)
	// Simulate an unavailable cache without stopping the developer's Redis.
	must(shared.Client.Close())
	request(owner, "GET", "/me", "", 200)
	request(owner, "GET", "/tracks/top", "", 200)
	request(owner, "POST", "/reports", report, 503)
	request(owner, "POST", fmt.Sprintf("/tracks/%d/publish", track), "", 200)
	if !strings.Contains(request(owner, "POST", "/plays", data, 200), "false") {
		t.Fatal("database fallback counted a duplicate")
	}
	request(owner, "POST", fmt.Sprintf("/tracks/%d/unpublish", track), "", 200)
	request(owner, "POST", "/auth/logout", "", 200)
	request(owner, "GET", "/me", "", 401)

	db.Close()
	request(owner, "GET", "/me", "", 503)
	request("", "GET", "/me", "", 401)
}
