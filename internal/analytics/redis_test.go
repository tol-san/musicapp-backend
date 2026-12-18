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
	"github.com/jackc/pgx/v5/pgxpool"

	"musicapp/internal/auth"
	"musicapp/internal/catalog"
	"musicapp/internal/media"
	"musicapp/internal/platform/cache"
)

func TestRedisActivity(t *testing.T) {
	ctx := t.Context()
	dbURL, redisURL := os.Getenv("ACTIVITY_TEST_DATABASE_URL"), os.Getenv("TEST_REDIS_URL")
	if dbURL == "" || redisURL == "" {
		t.Skip("requires migrated disposable PostgreSQL and Redis")
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := pgxpool.New(ctx, dbURL)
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
	must(db.QueryRow(ctx, "INSERT INTO artists(owner_id,name,username) VALUES($1,'Example',$2) RETURNING id", uid, strings.ToLower(rand.Text())).Scan(&artist))
	must(db.QueryRow(ctx, `INSERT INTO tracks(owner_id,title,status,visibility,published_at,rights_confirmed_at,duration_sec,original_key,hls_manifest_key)
 VALUES($1,$2,'ready','public',now(),now(),40,$2,'master.m3u8') RETURNING id`, uid, title).Scan(&track))
	_, err = db.Exec(ctx, "INSERT INTO track_artists(track_id,artist_id,role) VALUES($1,$2,'main')", track, artist)
	must(err)

	r := chi.NewRouter()
	ah := auth.NewHandler(svc, nil)
	ah.Routes(r)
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
	ttl := shared.Client.TTL(ctx, key).Val()
	if ttl <= 0 || ttl > time.Minute {
		t.Fatal("session not cached", ttl)
	}
	// A hit must not touch PostgreSQL.
	if _, err := auth.NewService(nil, nil, "test").WithCache(shared).UserByToken(ctx, listener); err != nil {
		t.Fatal(err)
	}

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
	_, err = db.Exec(ctx, "UPDATE plays SET played_at=now()-interval '2 days' WHERE user_id=$1", lid)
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
	request(listener, "POST", "/auth/logout", "", 200)
	request(listener, "GET", "/me", "", 401)
	if shared.Client.Get(ctx, key).Val() != "revoked" {
		t.Fatal("revocation not cached")
	}

	// Simulate an unavailable cache without stopping the developer's Redis.
	must(shared.Client.Close())
	request(owner, "GET", "/me", "", 200)
	request(owner, "GET", "/tracks/top", "", 200)
	request(owner, "POST", "/reports", report, 503)
	request(owner, "POST", "/auth/logout", "", 503)
	request(owner, "POST", fmt.Sprintf("/tracks/%d/publish", track), "", 200)
	if !strings.Contains(request(owner, "POST", "/plays", data, 200), "false") {
		t.Fatal("database fallback counted a duplicate")
	}
	request(owner, "POST", fmt.Sprintf("/tracks/%d/unpublish", track), "", 200)
}
