package social_test

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"musicapp/internal/analytics"
	"musicapp/internal/auth"
	"musicapp/internal/catalog"
	"musicapp/internal/social"
)

func TestDiscovery(t *testing.T) {
	url := os.Getenv("DISCOVERY_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set DISCOVERY_TEST_DATABASE_URL to a disposable migrated database")
	}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	ctx := t.Context()
	db, err := pgxpool.New(ctx, url)
	check(err)
	defer db.Close()
	svc := auth.NewService(db, nil, "test")
	login := func() (string, int64) {
		email := rand.Text() + "@example.org"
		token, u, err := svc.LoginWithProvider(ctx, "email", email, email, true, "", "test")
		check(err)
		return token, u.ID
	}
	a, uid := login()
	b, _ := login()
	r := chi.NewRouter()
	r.Use(auth.NewHandler(svc, nil).RequireAuth)
	social.Handler{DB: db}.Routes(r)
	analytics.Handler{DB: db}.Routes(r)
	catalog.New(db).Routes(r)
	request := func(tok, method, path string, want int) string {
		t.Helper()
		req := httptest.NewRequest(method, path, nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s got %d want %d: %s", method, path, w.Code, want, w.Body.String())
		}
		return strings.TrimSpace(w.Body.String())
	}
	expect := func(tok, path string, want ...int64) {
		t.Helper()
		body := request(tok, "GET", path, 200)
		var items []struct {
			ID int64 `json:"id"`
		}
		check(json.Unmarshal([]byte(body), &items))
		var ids []int64
		for _, row := range items {
			ids = append(ids, row.ID)
		}
		if items == nil || !slices.Equal(ids, want) || strings.Contains(body, "original_key") {
			t.Fatalf("%s expected %v got %s", path, want, body)
		}
	}
	var artist int64
	check(db.QueryRow(ctx, "INSERT INTO artists(name) VALUES('Sample') RETURNING id").Scan(&artist))
	path := fmt.Sprintf("/artists/%d/follow", artist)
	request("", "POST", path, 401)
	request(a, "POST", "/artists/9223372036854775807/follow", 404)
	request(a, "POST", path, 204)
	request(a, "POST", path, 204)
	expect(a, "/me/following", artist)
	expect(b, "/me/following")
	request(b, "DELETE", path, 204)
	expect(a, "/me/following", artist)
	request(a, "DELETE", path, 204)
	request(a, "DELETE", path, 204)
	expect(a, "/me/following")

	song := func() int64 {
		var id int64
		check(db.QueryRow(ctx, `INSERT INTO tracks(title,duration_sec,status,original_key,hls_manifest_key,visibility,published_at)
 VALUES('Song',60,'ready',$1,'manifest','public',clock_timestamp()) RETURNING id`, rand.Text()).Scan(&id))
		return id
	}
	x, y, z := song(), song(), song()
	_, err = db.Exec(ctx, `INSERT INTO plays(user_id,track_id,seconds_listened,played_at)
 VALUES($1,$2,30,now()-interval '30 minutes'),($1,$3,32,now()-interval '20 minutes'),
 ($1,$2,34,now()-interval '10 minutes'),($1,$4,45,now())`, uid, x, y, z)
	check(err)
	_, err = db.Exec(ctx, "UPDATE tracks SET visibility='private' WHERE id=$1", z)
	check(err)
	expect(a, "/tracks/new-releases?limit=2", y, x)
	expect(a, "/me/history", x, y, x)
	expect(a, "/me/recently-played", x, y)
	expect(a, "/me/history?offset=1&limit=1", y)
	expect(a, "/me/recently-played?offset=2")
	expect(b, "/me/history")
	expect(b, "/me/recently-played")
	request("", "GET", "/me/history", 401)
	request(a, "GET", "/tracks/new-releases?limit=101", 400)
	request(a, "GET", "/me/history?offset=-1", 400)
	_, err = db.Exec(ctx, "UPDATE tracks SET removed_at=now() WHERE id=$1", x)
	check(err)
	expect(a, "/me/history", y)
	expect(a, "/me/recently-played", y)
	expect(a, "/tracks/new-releases?limit=1", y)
}
