// Import a prepared catalog as private tracks. No artist ownership changes.
package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	_ "github.com/go-sql-driver/mysql"
	"log"
	"musicapp/internal/platform/storage"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type artistLink struct {
	ID             int64 `json:"artist_id"`
	Apple          int64 `json:"apple_artist_id"`
	Name, Username string
}
type Track struct {
	Apple           int64  `json:"apple_artist_id"`
	LyricsStatus    string `json:"lyrics_status"`
	Release         string `json:"release_date"`
	Cover           string `json:"cover_url"`
	TrackNo         int    `json:"track_number"`
	Genre, Explicit string

	Number                                            int
	ArtistID                                          int64 `json:"artist_id"`
	Artist, Username, Title, Album, Directory, SHA256 string
	Video                                             string  `json:"youtube_id"`
	Duration                                          float64 `json:"duration_sec"`
	Key                                               string  `json:"-"`
	Source, Playback                                  string
}
type cue struct {
	MS   int    `json:"start_ms"`
	Text string `json:"text"`
}

var mark = regexp.MustCompile(`^\[(\d+):([0-5]\d)(?:\.(\d{1,3}))?\](.*)$`)
var tag = regexp.MustCompile(`(?i)^\[(ar|al|ti|au|by|length|re|ve):.*\]$`)

func parse(data []byte) (string, string, error) {
	var lines []cue
	for _, raw := range strings.Split(string(data), "\n") {
		s := strings.TrimSpace(raw)
		if s == "" || tag.MatchString(s) {
			continue
		}
		m := mark.FindStringSubmatch(s)
		if m == nil {
			return "", "", errors.New("invalid LRC")
		}
		min, _ := strconv.Atoi(m[1])
		sec, _ := strconv.Atoi(m[2])
		ms, _ := strconv.Atoi((m[3] + "000")[:3])
		lines = append(lines, cue{(min*60+sec)*1000 + ms, strings.TrimSpace(m[4])})
	}
	sort.SliceStable(lines, func(i, j int) bool { return lines[i].MS < lines[j].MS })
	merged := []cue{}
	for _, l := range lines {
		n := len(merged)
		if n > 0 && merged[n-1].MS == l.MS {
			merged[n-1].Text = strings.TrimSpace(merged[n-1].Text + " " + l.Text)
		} else {
			merged = append(merged, l)
		}
	}
	if len(merged) < 2 {
		return "", "", errors.New("missing cues")
	}
	var plain, source []string
	for _, l := range merged {
		plain = append(plain, l.Text)
		source = append(source, fmt.Sprintf("[%02d:%02d.%03d] %s", l.MS/60000, l.MS/1000%60, l.MS%1000, l.Text))
	}
	b, e := json.Marshal(map[string]any{"format": "lrc", "lyrics": strings.TrimSpace(strings.Join(plain, "\n")), "lines": merged})
	return strings.Join(source, "\n"), string(b), e
}
func hash(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }
func must(e error) {
	if e != nil {
		log.Fatal(e)
	}
}
func file(t Track, name string) ([]byte, error) {
	b, e := os.ReadFile(filepath.Join(t.Directory, name))
	if e == nil && (len(b) == 0 || name == "audio.mp3" && hash(b) != t.SHA256) {
		e = fmt.Errorf("invalid %s for #%d", name, t.Number)
	}
	return b, e
}

var files = map[string]string{"audio.mp3": "audio/mpeg", "metadata.json": "application/json", "lyrics.lrc": "text/plain; charset=utf-8", "lyrics.txt": "text/plain; charset=utf-8"}

func (t Track) include(f string) bool {
	return t.LyricsStatus != "unavailable" || !strings.HasPrefix(f, "lyrics.")
}

func catalog(khmer bool) []Track {
	prefix, expected := "global", 104
	links := map[int64]artistLink{}
	if khmer {
		prefix, expected = "khmer", 198
		var profiles []artistLink
		data, err := os.ReadFile("../artist-mapping.json")
		must(err)
		must(json.Unmarshal(data, &profiles))
		for _, a := range profiles {
			links[a.Apple] = a
		}
		if len(links) != 17 {
			log.Fatal("invalid Khmer artist mapping")
		}
	}

	b, e := os.ReadFile("manifest.json")
	must(e)
	var tracks []Track
	must(json.Unmarshal(b, &tracks))
	seen := map[string]bool{}
	var valid = regexp.MustCompile(`^[a-zA-Z0-9_-]{11}$`)
	for i := range tracks {
		t := &tracks[i]
		directoryID := t.ArtistID
		if khmer {
			a, ok := links[t.Apple]
			if !ok || a.Name != t.Artist || a.ID < 18 || a.ID > 34 || t.TrackNo < 1 || t.Genre == "" || !strings.HasPrefix(t.Cover, "https://") {
				log.Fatal("invalid artist or metadata ", t.Number)
			}
			if _, err := time.Parse("2006-01-02", t.Release); err != nil {
				log.Fatal(err)
			}
			switch t.LyricsStatus {
			case "synced", "captions_review", "unavailable":
			default:
				log.Fatal("invalid lyrics status")
			}
			directoryID, t.ArtistID, t.Username = t.Apple, a.ID, a.Username
		} else if t.LyricsStatus == "unavailable" {
			log.Fatal("missing global lyrics")
		}
		if !valid.MatchString(t.Video) || t.Directory != fmt.Sprintf("%d/%s", directoryID, t.Video) || t.Title == "" || t.Album == "" || t.Duration <= 0 {
			log.Fatal("invalid manifest row ", i)
		}
		for _, k := range []string{t.Video, t.SHA256, fmt.Sprintf("%d:%s", t.ArtistID, strings.ToLower(t.Title))} {
			if seen[k] {
				log.Fatal("duplicate manifest entry ", t.Number)
			}
			seen[k] = true
		}
		t.Key = "originals/6/" + prefix + "/" + t.SHA256 + "/"
		for f := range files {
			if !t.include(f) {
				continue
			}
			data, err := file(*t, f)
			must(err)
			if f == "lyrics.lrc" {
				t.Source, t.Playback, err = parse(data)
				must(err)
			}
			if f == "metadata.json" {
				var m Track
				must(json.Unmarshal(data, &m))
				if m.SHA256 != t.SHA256 || m.Video != t.Video || (!khmer && m.ArtistID != t.ArtistID) || (khmer && (m.Apple != t.Apple || m.Artist != t.Artist)) || m.Title != t.Title {
					log.Fatal("metadata mismatch ", t.Number)
				}
			}
		}
	}
	if len(tracks) != expected {
		log.Fatal("unexpected track count")
	}
	return tracks
}

type query interface{ QueryRow(string, ...any) *sql.Row }

func duplicate(db query, t Track) (bool, error) {
	var yes bool
	err := db.QueryRow(`SELECT EXISTS(SELECT 1 FROM tracks t LEFT JOIN track_artists a ON a.track_id=t.id LEFT JOIN uploads u ON u.track_id=t.id WHERE t.original_key=? OR u.id LIKE ? OR (a.artist_id=? AND LOWER(TRIM(t.title))=LOWER(TRIM(?))))`, t.Key+"audio.mp3", "%-"+t.SHA256, t.ArtistID, t.Title).Scan(&yes)
	return yes, err
}
func put(ctx context.Context, s *storage.Client, bucket string, t Track) error {
	for f, mime := range files {
		if !t.include(f) {
			continue
		}
		data, e := file(t, f)
		if e != nil {
			return e
		}
		key := t.Key + f
		_, e = s.Head(ctx, bucket, key)
		if storage.IsNotFound(e) {
			e = s.Upload(ctx, bucket, key, mime, data)
		}
		if e != nil {
			return e
		}
		copy, e := s.Download(ctx, bucket, key)
		if e != nil {
			return e
		}
		if hash(copy) != hash(data) {
			return fmt.Errorf("R2 checksum mismatch %d %s", t.Number, f)
		}
	}
	return nil
}
func insert(tx *sql.Tx, t Track) (int64, error) {
	var artist int64
	if e := tx.QueryRow("SELECT id FROM artists WHERE id=? AND name=? AND username=? FOR UPDATE", t.ArtistID, t.Artist, t.Username).Scan(&artist); e != nil {
		return 0, e
	}
	dup, e := duplicate(tx, t)
	if dup || e != nil {
		return 0, e
	}
	var album int64
	e = tx.QueryRow("SELECT id FROM albums WHERE artist_id=? AND title=? ORDER BY id LIMIT 1", artist, t.Album).Scan(&album)
	if errors.Is(e, sql.ErrNoRows) {
		r, err := tx.Exec("INSERT INTO albums(artist_id,title) VALUES(?,?)", artist, t.Album)
		if err != nil {
			return 0, err
		}
		album, e = r.LastInsertId()
	}
	if e != nil {
		return 0, e
	}
	key := t.Key + "audio.mp3"
	r, e := tx.Exec("INSERT INTO tracks(owner_id,album_id,title,original_key,visibility,duration_sec) VALUES(6,?,?,?,'private',?)", album, t.Title, key, int(t.Duration+0.5))
	if e != nil {
		return 0, e
	}
	id, e := r.LastInsertId()
	if e != nil {
		return 0, e
	}
	st, e := os.Stat(filepath.Join(t.Directory, "audio.mp3"))
	if e != nil {
		return 0, e
	}
	if _, e = tx.Exec("INSERT INTO uploads(id,user_id,object_key,content_type,size_bytes,expires_at,track_id) VALUES(?,6,?,'audio/mpeg',?,now(6)+INTERVAL 15 MINUTE,?)", "import-6-"+t.SHA256, key, st.Size(), id); e != nil {
		return 0, e
	}
	if _, e = tx.Exec("INSERT INTO track_artists(track_id,artist_id,role) VALUES(?,?,'main')", id, artist); e != nil {
		return 0, e
	}
	if t.Apple != 0 {
		if _, e = tx.Exec("UPDATE tracks SET release_date=?,track_number=?,cover_url=?,country_code='KH',is_explicit=? WHERE id=?", t.Release, t.TrackNo, t.Cover, t.Explicit == "explicit", id); e != nil {
			return 0, e
		}
		if _, e = tx.Exec("INSERT INTO genres(name) VALUES(?) ON DUPLICATE KEY UPDATE id=id", t.Genre); e != nil {
			return 0, e
		}
		if _, e = tx.Exec("INSERT INTO track_genres(track_id,genre_id) SELECT ?,id FROM genres WHERE name=?", id, t.Genre); e != nil {
			return 0, e
		}
	}
	if t.Playback != "" {
		if _, e = tx.Exec("INSERT INTO track_lyrics(track_id,lyrics,playback) VALUES(?,?,?)", id, t.Source, t.Playback); e != nil {
			return 0, e
		}
	}
	_, e = tx.Exec("INSERT INTO transcode_jobs(track_id) VALUES(?)", id)
	return id, e
}
func main() {
	apply := flag.Bool("apply", false, "upload and register private tracks")
	local := flag.Bool("local", false, "validate files only")
	khmer := flag.Bool("khmer", false, "use Khmer catalog and Apple-to-live artist mapping")
	flag.Parse()
	all := catalog(*khmer)
	fmt.Println("validated files:", len(all))
	if *local {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	db, e := sql.Open("mysql", os.Getenv("DATABASE_URL"))
	must(e)
	defer db.Close()
	db.SetMaxOpenConns(1)
	var ok int
	must(db.QueryRow("SELECT GET_LOCK('musicapp_global_import',0)").Scan(&ok))
	if ok != 1 {
		log.Fatal("import in progress")
	}
	must(db.QueryRow("SELECT COUNT(*) FROM artists WHERE name='Jay' AND owner_id=6 AND id=2").Scan(&ok))
	if ok != 1 {
		log.Fatal("unexpected owner")
	}
	var todo []Track
	for _, t := range all {
		must(db.QueryRow("SELECT COUNT(*) FROM artists WHERE id=? AND name=? AND username=?", t.ArtistID, t.Artist, t.Username).Scan(&ok))
		if ok != 1 {
			log.Fatal("artist mismatch ", t.Number)
		}
		dup, err := duplicate(db, t)
		must(err)
		if dup {
			fmt.Println("skip", t.Number)
			continue
		}
		todo = append(todo, t)
	}
	fmt.Printf("new=%d skipped=%d\n", len(todo), len(all)-len(todo))
	if !*apply || len(todo) == 0 {
		return
	}
	bucket := os.Getenv("R2_ORIGINALS_BUCKET")
	if bucket != "music-originals" {
		log.Fatal("unexpected bucket")
	}
	s, e := storage.New(ctx, storage.Config{Endpoint: os.Getenv("R2_ENDPOINT"), AccessKey: os.Getenv("R2_ACCESS_KEY"), SecretKey: os.Getenv("R2_SECRET_KEY"), Region: os.Getenv("R2_REGION")})
	must(e)
	var wg sync.WaitGroup
	tasks := make(chan Track, len(todo))
	for _, t := range todo {
		tasks <- t
	}
	close(tasks)
	errs := make(chan error, len(todo))
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for t := range tasks {
				if err := put(ctx, s, bucket, t); err != nil {
					errs <- err
					return
				}
				fmt.Println("verified", t.Number)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		must(err)
	}
	tx, e := db.BeginTx(ctx, nil)
	must(e)
	count := 0
	for _, t := range todo {
		id, err := insert(tx, t)
		if err != nil {
			tx.Rollback()
			log.Fatal(t.Number, " ", err)
		}
		if id > 0 {
			count++
			fmt.Println("registered", t.Number, id)
		}
	}
	must(tx.Commit())
	fmt.Println("committed", count)
}
