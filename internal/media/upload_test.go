package media

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"musicapp/internal/auth"
	"musicapp/internal/catalog"
	storedb "musicapp/internal/platform/mysqlstore"
	"musicapp/internal/platform/queue"
	"musicapp/internal/platform/storage"
	"musicapp/internal/search"
)

const testSecret = "0123456789abcdef0123456789abcdef"

func TestSigner(t *testing.T) {
	for _, origin := range []string{"http://media.example", "https://media.example/path", ""} {
		if _, err := NewSigner(origin, testSecret); err == nil {
			t.Fatalf("accepted %q", origin)
		}
	}
	s, err := NewSigner("https://media.example", testSecret)
	if err != nil {
		t.Fatal(err)
	}
	stream := s.Sign(17)
	u, err := url.Parse(stream.URL)
	if err != nil {
		t.Fatal(err)
	}
	variant := strings.Replace(u.Path, "master.m3u8", "64k/segment_001.ts", 1)
	if key, ok := s.VerifyPath(variant); !ok || key != "hls/17/64k/segment_001.ts" {
		t.Fatal("segment rejected")
	}
	for _, path := range []string{strings.Replace(variant, "/17/", "/18/", 1), variant + "/other", u.Path + "/../secret"} {
		if _, ok := s.VerifyPath(path); ok {
			t.Fatalf("accepted invalid path %s", path)
		}
	}
	if !strings.HasSuffix(stream.URL, "/hls/17/master.m3u8") || time.Until(stream.ExpiresAt) < 29*time.Minute {
		t.Fatal("bad ticket")
	}
}

func TestUpload(t *testing.T) {
	dbURL, endpoint := os.Getenv("MEDIA_TEST_DATABASE_URL"), os.Getenv("MEDIA_TEST_ENDPOINT")
	if dbURL == "" || endpoint == "" {
		t.Skip("requires disposable migrated MySQL and S3-compatible storage")
	}
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := storedb.Connect(ctx, dbURL)
	check(err)
	defer db.Close()
	store, err := storage.New(ctx, storage.Config{Endpoint: endpoint, AccessKey: "localtest", SecretKey: "localtestonly", Region: "us-east-1"})
	check(err)
	const originals, media = "test-originals", "test-media"
	check(store.EnsureBucket(ctx, originals))
	check(store.EnsureBucket(ctx, media))
	q, err := queue.NewInsertOnly(ctx, db)
	check(err)
	cat := catalog.New(db)
	svc := NewService(store, originals, db, q)
	signer, err := NewSigner("https://media.example", testSecret)
	check(err)
	authSvc := auth.NewService(db, nil, "test")
	login := func() string {
		email := rand.Text() + "@example.com"
		token, _, err := authSvc.LoginWithProvider(ctx, "email", email, email, true, "", "test")
		check(err)
		return token
	}
	owner, other := login(), login()
	r := chi.NewRouter()
	r.Use(auth.NewHandler(authSvc, nil).RequireAuth)
	cat.Routes(r)
	NewHandler(svc, signer).Routes(r)
	request := func(token, method, path, body string, want int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("%s %s got %d want %d: %s", method, path, rec.Code, want, rec.Body.String())
		}
		return rec.Body.Bytes()
	}
	audioFile := filepath.Join(t.TempDir(), "sample.wav")
	check(exec.Command("ffmpeg", "-loglevel", "error", "-f", "lavfi", "-i", "sine=duration=8", audioFile).Run())
	audio, err := os.ReadFile(audioFile)
	check(err)
	body := fmt.Sprintf(`{"content_type":"audio/wav","size":%d}`, len(audio))
	request("", "POST", "/uploads", body, 401)
	request(owner, "POST", "/uploads", body, 403)
	for _, token := range []string{owner, other} {
		profile := fmt.Sprintf(`{"name":"Test Artist","username":"%s"}`, rand.Text())
		request(token, "POST", "/artists", profile, 201)
		request(token, "POST", "/artists", profile, 409)
	}
	var album catalog.Album
	check(json.Unmarshal(request(other, "POST", "/albums", `{"title":"Other album"}`, 201), &album))
	var cancelled UploadTicket
	check(json.Unmarshal(request(owner, "POST", "/uploads", body, 201), &cancelled))
	request(other, "DELETE", "/uploads/"+cancelled.ID, "", 404)
	request(owner, "DELETE", "/uploads/"+cancelled.ID, "", 204)
	request(owner, "DELETE", "/uploads/"+cancelled.ID, "", 204)
	request(owner, "POST", "/tracks", fmt.Sprintf(`{"upload_id":"%s","title":"Cancelled","rights_confirmed":true}`, cancelled.ID), 404)
	var ticket UploadTicket
	check(json.Unmarshal(request(owner, "POST", "/uploads", body, 201), &ticket))
	u, err := url.Parse(ticket.URL)
	check(err)
	signed := u.Query().Get("X-Amz-SignedHeaders")
	if !strings.Contains(signed, "content-length") || !strings.Contains(signed, "if-none-match") {
		t.Fatal("missing signed headers", signed)
	}
	put := func() int {
		req, err := http.NewRequest("PUT", ticket.URL, bytes.NewReader(audio))
		check(err)
		for k, v := range ticket.Headers {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		check(err)
		defer resp.Body.Close()
		if resp.StatusCode != 200 && resp.StatusCode != 412 {
			b, _ := io.ReadAll(resp.Body)
			t.Fatalf("storage PUT %d %s", resp.StatusCode, b)
		}
		return resp.StatusCode
	}
	if put() != 200 || put() != 412 {
		t.Fatal("expected create-only PUT")
	}
	title := rand.Text()
	data := fmt.Sprintf(`{"upload_id":"%s","rights_confirmed":true,"title":"%s"}`, ticket.ID, title)
	request(other, "POST", "/tracks", data, 404)
	request(owner, "POST", "/tracks", strings.Replace(data, "true", "false", 1), 400)
	request(owner, "POST", "/tracks", fmt.Sprintf(`%s,"album_id":%d}`, data[:len(data)-1], album.ID), 422)
	var track catalog.Track
	check(json.Unmarshal(request(owner, "POST", "/tracks", data, 201), &track))
	if track.Visibility != "private" || track.Status != "uploaded" {
		t.Fatal(track)
	}
	var retry catalog.Track
	check(json.Unmarshal(request(owner, "POST", "/tracks", data, 201), &retry))
	if track.ID != retry.ID {
		t.Fatal("duplicate track")
	}
	path := fmt.Sprintf("/tracks/%d", track.ID)
	request(owner, "DELETE", "/uploads/"+ticket.ID, "", 404)
	request(owner, "DELETE", path+"?only_failed=true", "", 404)
	request(other, "POST", path+"/retry", "", 404)
	request(owner, "POST", path+"/retry", "", 409)
	// Simulate a terminal failure before starting the real worker.
	_, err = db.Exec(ctx, `DELETE FROM transcode_jobs WHERE track_id=$1`, fmt.Sprint(track.ID))
	check(err)
	_, err = cat.BeginProcessing(ctx, track.ID)
	check(err)
	check(cat.Failed(ctx, track.ID))
	request(owner, "POST", path+"/retry", "", 202)
	request(owner, "POST", path+"/retry", "", 409)
	request(owner, "POST", path+"/publish", "", 409)
	request(owner, "GET", path+"/stream", "", 409)
	request(other, "GET", path, "", 404)
	request(other, "POST", path+"/publish", "", 404)
	workers := &TranscodeTrackWorker{Catalog: cat, Store: store, OriginalsBucket: originals, MediaBucket: media}
	worker, err := queue.New(ctx, db, workers)
	check(err)
	check(worker.Start(ctx))
	defer worker.Stop(context.Background())
	deadline := time.Now().Add(20 * time.Second)
	for track.Status != "ready" {
		if time.Now().After(deadline) || track.Status == "failed" {
			t.Fatalf("processing ended in %s", track.Status)
		}
		time.Sleep(100 * time.Millisecond)
		check(json.Unmarshal(request(owner, "GET", path, "", 200), &track))
	}
	request(owner, "GET", "/me/tracks", "", 200)
	request(owner, "GET", path+"/stream", "", 200)
	request(other, "GET", path+"/stream", "", 404)
	find := func(want int) {
		hits, err := search.NewService(db).Search(ctx, title, 20)
		check(err)
		if len(hits.Tracks) != want {
			t.Fatalf("search returned %d, want %d", len(hits.Tracks), want)
		}
	}
	find(0)
	request(owner, "POST", path+"/publish", "", 200)
	find(1)
	var stream Stream
	check(json.Unmarshal(request(other, "GET", path+"/stream", "", 200), &stream))
	dir := t.TempDir()
	prefix := fmt.Sprintf("hls/%d/", track.ID)
	download := func(file string) {
		b, err := store.Download(ctx, media, prefix+file)
		check(err)
		name := filepath.Join(dir, file)
		check(os.MkdirAll(filepath.Dir(name), 0700))
		check(os.WriteFile(name, b, 0600))
	}
	download("master.m3u8")
	for _, quality := range []string{"64k", "128k", "256k"} {
		download(quality + "/index.m3u8")
		download(quality + "/segment_000.ts")
		download(quality + "/segment_001.ts")
	}
	cmd := exec.Command("node", "--test", "../../edge/worker.test.mjs")
	cmd.Env = append(os.Environ(), "TEST_STREAM="+stream.URL, "TEST_HLS="+dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("edge: %s %v", out, err)
	}
	request(other, "DELETE", path, "", 404)
	request(owner, "POST", path+"/unpublish", "", 200)
	request(other, "GET", path+"/stream", "", 404)
	find(0)
	request(owner, "DELETE", path, "", 204)
	request(owner, "GET", path+"/stream", "", 404)
	request(owner, "POST", "/uploads", body, 201)
	request(owner, "POST", "/uploads", body, 201)
	request(owner, "POST", "/uploads", body, 429)
	_, err = db.Exec(ctx, "UPDATE uploads SET expires_at=now(6)-INTERVAL 2 hour WHERE user_id=(SELECT owner_id FROM tracks WHERE id=$1)", track.ID)
	check(err)
	_, err = db.Exec(ctx, "UPDATE tracks SET removed_at=now(6)-INTERVAL 2 hour WHERE id=$1", track.ID)
	check(err)
	check((Cleanup{DB: db, Store: store, OriginalsBucket: originals, MediaBucket: media}).sweep(ctx))
	var cleaned int
	check(db.QueryRow(ctx, "SELECT count(*) FROM uploads WHERE user_id=(SELECT owner_id FROM tracks WHERE id=$1) AND cleaned_at IS NOT NULL", track.ID).Scan(&cleaned))
	if cleaned != 4 {
		t.Fatalf("cleaned %d tickets", cleaned)
	}
	if _, err := store.Head(ctx, media, prefix+"master.m3u8"); !storage.IsNotFound(err) {
		t.Fatalf("manifest still available: %v", err)
	}
}
