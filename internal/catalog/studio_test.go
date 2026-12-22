package catalog_test

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"musicapp/internal/analytics"
	"musicapp/internal/auth"
	"musicapp/internal/catalog"
	storedb "musicapp/internal/platform/mysqlstore"
)

func TestStudioValidation(t *testing.T) {
	router := chi.NewRouter()
	catalog.New(nil).Routes(router)
	analytics.Handler{}.Routes(router)
	for _, tc := range []struct{ method, url, body string }{
		{"GET", "/me/analytics/audience?days=366", ""},
		{"GET", "/me/analytics?days=7&days=1", ""},
		{"PUT", "/tracks/1/schedule", `{"scheduled_at":"invalid"}`},
		{"PUT", "/albums/1/schedule", `{"scheduled_at":null}`},
		{"POST", "/albums/1/publish", `{}`},
		{"POST", "/albums/1/publish", `{"track_ids":[7,7]}`},
		{"PUT", "/albums/1/order", `{"track_ids":[7,7]}`},
		{"PUT", "/albums/1/order", `{"track_ids":[]}`},
		{"PATCH", "/tracks/1", `{"release_date":"2026-02-29"}`},
	} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(tc.method, tc.url, strings.NewReader(tc.body)))
		if w.Code != 400 {
			t.Errorf("%s %s: %d", tc.method, tc.url, w.Code)
		}
	}
}

func TestArtistStudio(t *testing.T) {
	url := os.Getenv("CREATOR_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("requires a disposable migrated creator database")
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
	exec := func(sql string, args ...any) { t.Helper(); _, err := db.Exec(ctx, sql, args...); check(err) }
	authSvc := auth.NewService(db, nil, "test")
	login := func() (string, int64) {
		email := rand.Text() + "@example.org"
		token, u, err := authSvc.LoginWithProvider(ctx, "email", email, email, true, "", "test")
		check(err)
		return token, u.ID
	}
	owner, uid := login()
	other, listener := login()
	router := chi.NewRouter()
	router.Use(auth.NewHandler(authSvc, nil).RequireAuth)
	svc := catalog.New(db)
	svc.Routes(router)
	analytics.Handler{DB: db}.Routes(router)
	call := func(token, method, path, body string, status int) string {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != status {
			t.Fatalf("%s %s = %d, want %d: %s", method, path, rec.Code, status, rec.Body.String())
		}
		return rec.Body.String()
	}
	var artist catalog.Artist
	check(json.Unmarshal([]byte(call(owner, "POST", "/artists", fmt.Sprintf(`{"name":"Studio","username":"%s"}`, rand.Text()), 201)), &artist))
	var al catalog.Album
	check(json.Unmarshal([]byte(call(owner, "POST", "/albums", `{"title":"Test Album"}`, 201)), &al))
	album := fmt.Sprintf("/albums/%d", al.ID)
	addTrack := func(title string) int64 {
		var id int64
		check(db.InsertID(ctx, `INSERT INTO tracks(owner_id,title,original_key,album_id,status,duration_sec,hls_manifest_key,rights_confirmed_at)
    VALUES ($1,$2,$3,$4,'ready',90,'manifest',now(6))`, uid, title, rand.Text(), al.ID).Scan(&id))
		return id
	}
	first, second := addTrack("One"), addTrack("Two")
	track := fmt.Sprintf("/tracks/%d", first)
	source := "/me" + track + "/lyrics"
	timed := `{"lyrics":"[00:00.50]First\n[00:02.125]Second"}`
	call(other, "PUT", source, timed, 404)
	call(other, "GET", source, "", 404)
	call(owner, "GET", source, "", 200)
	call(owner, "PUT", source, `{"lyrics":"Plain"}`, 200)
	call(owner, "PUT", source, timed, 200)
	call(owner, "PUT", source, `{"lyrics":"[00:99]bad"}`, 400)
	if !strings.Contains(call(owner, "GET", source, "", 200), "[00:02.125]Second") {
		t.Fatal("missing editable source")
	}
	call(other, "GET", track+"/lyrics", "", 404)
	order := fmt.Sprintf(`{"track_ids":[%d,%d]}`, second, first)
	call(other, "GET", "/me"+album, "", 404)
	call(other, "PUT", album+"/order", order, 404)
	call(owner, "PUT", album+"/order", order, 204)
	call(owner, "PUT", album+"/order", fmt.Sprintf(`{"track_ids":[%d]}`, first), 409)
	var details struct{ Tracks []catalog.Track }
	check(json.Unmarshal([]byte(call(owner, "GET", "/me"+album, "", 200)), &details))
	if len(details.Tracks) != 2 || details.Tracks[0].ID != second || details.Tracks[1].TrackNumber == nil || *details.Tracks[1].TrackNumber != 2 {
		t.Fatal(details)
	}
	call(owner, "PATCH", track, `{"release_date":"2027-01-02"}`, 200)
	future := fmt.Sprintf(`{"scheduled_at":%q}`, time.Now().Add(time.Hour).UTC().Format(time.RFC3339))
	call(other, "PUT", album+"/schedule", future, 404)
	call(other, "PUT", track+"/schedule", future, 404)
	call(owner, "PUT", track+"/schedule", `{"scheduled_at":"2001-01-01T00:00:00Z"}`, 400)
	exec("UPDATE tracks SET rights_confirmed_at=NULL WHERE id=$1", second)
	call(other, "POST", album+"/publish", order, 404)
	call(owner, "POST", album+"/publish", order, 409)
	call(other, "GET", track, "", 404)
	call(owner, "PUT", album+"/schedule", future, 409)
	exec("UPDATE tracks SET rights_confirmed_at=now(6) WHERE id=$1", second)
	scheduled := func(want int) {
		t.Helper()
		var n int
		check(db.QueryRow(ctx, "SELECT count(*) FROM tracks WHERE album_id=$1 AND scheduled_at IS NOT NULL", al.ID).Scan(&n))
		if n != want {
			t.Fatalf("scheduled %d want %d", n, want)
		}
	}
	scheduled(0)
	call(owner, "PUT", track+"/schedule", future, 204)
	scheduled(1)
	call(owner, "DELETE", track+"/schedule", "", 204)
	scheduled(0)
	call(owner, "PUT", album+"/schedule", future, 204)
	scheduled(2)
	if !strings.Contains(call(owner, "GET", track, "", 200), `"scheduled_at":"`) {
		t.Fatal("missing schedule")
	}
	call(other, "GET", track, "", 404)
	call(other, "GET", album, "", 404)
	n, err := svc.PublishDue(ctx)
	check(err)
	if n != 0 {
		t.Fatal("early publication")
	}
	call(owner, "DELETE", album+"/schedule", "", 204)
	scheduled(0)
	call(owner, "PUT", album+"/schedule", future, 204)
	exec("UPDATE albums SET scheduled_at=now(6)-INTERVAL 1 minute WHERE id=$1", al.ID)
	exec("UPDATE tracks SET scheduled_at=now(6)-INTERVAL 1 minute WHERE album_id=$1", al.ID)
	type result struct {
		n   int64
		err error
	}
	done := make(chan result, 2)
	for range 2 {
		go func() { n, err := svc.PublishDue(ctx); done <- result{n, err} }()
	}
	x, y := <-done, <-done
	check(x.err)
	check(y.err)
	if x.n+y.n != 2 || x.n*y.n != 0 {
		t.Fatal("duplicate or split release", x, y)
	}
	scheduled(0)
	var lyrics struct {
		Lyrics string
		Lines  []struct {
			Start int `json:"start_ms"`
			End   int `json:"end_ms"`
			Text  string
		}
	}
	check(json.Unmarshal([]byte(call(other, "GET", track+"/lyrics", "", 200)), &lyrics))
	if lyrics.Lyrics != "First\nSecond" || len(lyrics.Lines) != 2 || lyrics.Lines[1].Start != 2125 || lyrics.Lines[1].Text != "Second" {
		t.Fatal(lyrics)
	}
	for format, content := range map[string]string{
		"srt":  "1\n00:00:01,500 --> 00:00:03,000\nHello",
		"vtt":  "WEBVTT\n\n00:01.500 --> 00:03.000\nHello",
		"ttml": `<tt><body><p begin="1.5s" end="3s">Hello</p></body></tt>`,
	} {
		payload, err := json.Marshal(map[string]string{"format": format, "lyrics": content})
		check(err)
		call(owner, "PUT", source, string(payload), 200)
		var original struct{ Format, Lyrics string }
		check(json.Unmarshal([]byte(call(owner, "GET", source, "", 200)), &original))
		if original.Format != format || original.Lyrics != content {
			t.Fatal(original)
		}
		check(json.Unmarshal([]byte(call(other, "GET", track+"/lyrics", "", 200)), &lyrics))
		if lyrics.Lyrics != "Hello" || len(lyrics.Lines) != 1 || lyrics.Lines[0].Start != 1500 || lyrics.Lines[0].End != 3000 {
			t.Fatal(lyrics)
		}
	}
	if strings.Contains(call(other, "GET", track, "", 200), "scheduled_at") {
		t.Fatal("listener received schedule")
	}
	call(other, "GET", album, "", 200)
	call(owner, "PUT", track+"/schedule", future, 409)
	call(owner, "POST", track+"/unpublish", "", 200)
	call(owner, "PUT", album+"/schedule", future, 204)
	scheduled(1)
	call(owner, "POST", album+"/publish", order, 409)
	scheduled(1)
	call(owner, "POST", album+"/publish", fmt.Sprintf(`{"track_ids":[%d]}`, first), 204)
	call(other, "GET", track, "", 200)
	scheduled(0)

	const audience = "/me/analytics/audience?days=7"
	call(other, "GET", audience, "", 404)
	call(other, "POST", "/artists", fmt.Sprintf(`{"name":"Other","username":"%s"}`, rand.Text()), 201)
	for range 5 {
		_, fan := login()
		exec("INSERT INTO plays(user_id,track_id,country_code) VALUES($1,$2,'KH')", fan, first)
	}
	exec(`INSERT INTO plays(user_id,track_id,country_code,played_at) VALUES
  ($1,$2,'US',now(6)-INTERVAL 1 hour),($1,$3,NULL,now(6)-INTERVAL 26 hour),
  ($1,$2,'US',now(6)-INTERVAL 8 day)`, listener, first, second)
	exec("INSERT INTO artist_follows(user_id,artist_id) VALUES($1,$2) ON DUPLICATE KEY UPDATE user_id=user_id", listener, artist.ID)
	exec("INSERT INTO liked_tracks(user_id,track_id) VALUES($1,$2)", listener, first)
	var dash struct {
		Top   []catalog.Track `json:"top_tracks"`
		Plays int
	}
	check(json.Unmarshal([]byte(call(owner, "GET", "/me/analytics?days=7", "", 200)), &dash))
	if dash.Plays != 7 || len(dash.Top) != 2 || dash.Top[0].ID != first {
		t.Fatal(dash)
	}
	type counts struct {
		Plays     int
		Listeners int `json:"unique_listeners"`
		Followers int `json:"follower_change"`
		Likes     int `json:"like_change"`
	}
	report := func(token string) string { return call(token, "GET", audience, "", 200) }
	var stats struct {
		Current, Previous, Change counts
		Daily                     []counts
		Countries                 []struct {
			Code  string `json:"country_code"`
			Plays int
		}
	}
	data := report(owner)
	check(json.Unmarshal([]byte(data), &stats))
	if !strings.Contains(data, `"engagement_complete":false`) || !strings.Contains(data, `"follower_change":null`) {
		t.Fatal("incomplete comparisons must be marked", data)
	}
	if stats.Current != (counts{7, 6, 1, 1}) || stats.Previous.Plays != 1 || stats.Change.Plays != 6 || stats.Change.Listeners != 5 ||
		len(stats.Daily) != 7 || stats.Daily[0].Plays != 0 || stats.Daily[5].Plays != 1 || stats.Daily[6].Plays != 6 ||
		len(stats.Countries) != 1 || stats.Countries[0].Code != "KH" || stats.Countries[0].Plays != 5 || strings.Contains(data, "user_id") {
		t.Fatal(data)
	}
	exec("DELETE FROM artist_follows WHERE artist_id=$1", artist.ID)
	exec("DELETE FROM liked_tracks WHERE track_id=$1", first)
	check(json.Unmarshal([]byte(report(owner)), &stats))
	if stats.Current.Followers != 0 || stats.Current.Likes != 0 {
		t.Fatal("missing removal events")
	}
	check(json.Unmarshal([]byte(report(other)), &stats))
	if stats.Current != (counts{}) || len(stats.Countries) != 0 {
		t.Fatal("audience leaked")
	}

	// A move must not accidentally release a song as a standalone single.
	call(owner, "POST", track+"/unpublish", "", 200)
	call(owner, "PUT", track+"/schedule", future, 204)
	moved := call(owner, "PATCH", track, `{"album_id":null}`, 200)
	if !strings.Contains(moved, `"scheduled_at":null`) {
		t.Fatal(moved)
	}
	call(owner, "PUT", track+"/schedule", future, 204)
	call(owner, "DELETE", track, "", 204)
	call(owner, "GET", track, "", 404)
	check(json.Unmarshal([]byte(report(owner)), &stats))
	if stats.Current.Plays != 1 || stats.Previous.Plays != 0 || len(stats.Countries) != 0 {
		t.Fatal("removed track counted", stats)
	}

	remaining := fmt.Sprintf("/tracks/%d", second)
	call(owner, "POST", remaining+"/unpublish", "", 200)
	call(owner, "PUT", album+"/schedule", future, 204)
	call(owner, "DELETE", album, "", 204)
	if !strings.Contains(call(owner, "GET", remaining, "", 200), `"scheduled_at":null`) {
		t.Fatal("album deletion left schedule")
	}

	// A published single must not reveal its draft album through any listener endpoint.
	call(owner, "POST", remaining+"/publish", "", 200)
	for _, scheduledRelease := range []bool{false, true} {
		var draft catalog.Album
		check(json.Unmarshal([]byte(call(owner, "POST", "/albums", `{"title":"Hidden Album","release_date":"2030-01-01"}`, 201)), &draft))
		path := fmt.Sprintf("/albums/%d", draft.ID)
		call(owner, "POST", path+"/publish", `{"track_ids":[]}`, 409)
		call(owner, "PATCH", remaining, fmt.Sprintf(`{"album_id":%d,"track_number":1}`, draft.ID), 200)
		call(other, "GET", path, "", 404)
		if card := call(other, "GET", remaining, "", 200); !strings.Contains(card, `"album_id":null`) || strings.Contains(card, "Hidden Album") || strings.Contains(card, "2030-01-01") {
			t.Fatal(card)
		}
		if own := call(owner, "GET", "/me"+path, "", 200); !strings.Contains(own, `"published_at":null`) || !strings.Contains(own, `"visibility":"public"`) {
			t.Fatal(own)
		}
		call(owner, "PUT", path+"/schedule", future, 204)
		call(other, "GET", path, "", 404)
		call(owner, "DELETE", path+"/schedule", "", 204)
		call(other, "GET", path, "", 404)
		if scheduledRelease {
			// An expired empty schedule must never publish a later addition.
			call(owner, "PUT", path+"/schedule", future, 204)
			call(owner, "PATCH", remaining, `{"album_id":null}`, 200)
			exec("UPDATE albums SET scheduled_at=now(6)-INTERVAL 1 minute WHERE id=$1", draft.ID)
			_, err := svc.PublishDue(ctx)
			check(err)
			call(owner, "PATCH", remaining, fmt.Sprintf(`{"album_id":%d}`, draft.ID), 200)
			_, err = svc.PublishDue(ctx)
			check(err)
			call(other, "GET", path, "", 404)

			call(owner, "PUT", path+"/schedule", future, 204)
			exec("UPDATE albums SET scheduled_at=now(6)-INTERVAL 1 minute WHERE id=$1", draft.ID)
			_, err = svc.PublishDue(ctx)
			check(err)
		} else {
			call(owner, "POST", path+"/publish", `{"track_ids":[]}`, 204)
		}
		call(other, "GET", path, "", 200)
		if card := call(other, "GET", remaining, "", 200); !strings.Contains(card, "Hidden Album") {
			t.Fatal(card)
		}
	}
}
