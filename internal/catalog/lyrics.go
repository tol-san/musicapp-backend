package catalog

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"musicapp/internal/platform/httpx"
)

type lyricLine struct {
	StartMS int    `json:"start_ms"`
	Text    string `json:"text"`
}

var timestamp = regexp.MustCompile(`^\[([0-9]{1,3}):([0-5][0-9])(?:\.([0-9]{1,3}))?\]`)
var timePrefix = regexp.MustCompile(`^\[[0-9]+:`)
var lyricTag = regexp.MustCompile(`(?i)^\[(ar|al|ti|au|by|re|ve|length):[^\]]*\]$`)

// Store the editable source once. Return plain text alongside cues for older clients.
func parseLyrics(source string) (string, []lyricLine, error) {
	if len(source) > 128*1024 || strings.TrimSpace(source) == "" || strings.ContainsRune(source, 0) {
		return "", nil, errors.New("Enter lyrics up to 128 KiB.")
	}
	var cues []lyricLine
	var lines []string
	plain := false
	for i, raw := range strings.Split(source, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || lyricTag.MatchString(line) {
			continue
		}
		m := timestamp.FindStringSubmatch(line)
		if m == nil {
			if timePrefix.MatchString(line) {
				return "", nil, fmt.Errorf("Invalid timestamp on line %d. Use [mm:ss.xx].", i+1)
			}
			plain = true
			continue
		}
		minutes, _ := strconv.Atoi(m[1])
		seconds, _ := strconv.Atoi(m[2])
		fraction, _ := strconv.Atoi((m[3] + "000")[:3])
		start := (minutes*60+seconds)*1000 + fraction
		text := strings.TrimSpace(line[len(m[0]):])
		if timePrefix.MatchString(text) || len(cues) > 0 && start <= cues[len(cues)-1].StartMS {
			return "", nil, fmt.Errorf("Use one timestamp per line in increasing order. Check line %d.", i+1)
		}
		if len(cues) >= 1000 {
			return "", nil, errors.New("Use at most 1000 timed lines.")
		}
		cues = append(cues, lyricLine{start, text})
		lines = append(lines, text)
	}
	if len(cues) == 0 {
		return source, nil, nil
	}
	text := strings.TrimSpace(strings.Join(lines, "\n"))
	if plain || text == "" {
		return "", nil, errors.New("Add a timestamp to each lyric line or use plain text.")
	}
	return text, cues, nil
}

func (s *Service) lyrics(w http.ResponseWriter, r *http.Request) {
	var source string
	var updated time.Time
	track := id(r)
	err := s.db.QueryRow(r.Context(), `SELECT l.lyrics,l.updated_at FROM track_lyrics l JOIN published_tracks t ON t.id=l.track_id WHERE t.id=$1`, track).Scan(&source, &updated)
	if err != nil {
		respond(w, 0, nil, err)
		return
	}
	text, cues, err := parseLyrics(source)
	if err != nil {
		text = source
		cues = nil
	} // Existing free-form lyrics are still readable.
	if cues == nil {
		cues = []lyricLine{}
	}
	httpx.JSON(w, 200, map[string]any{"track_id": track, "updated_at": updated, "lyrics": text, "lines": cues})
}

func (s *Service) lyricSource(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	s.one(w, r, `SELECT JSON_OBJECT('lyrics',coalesce(l.lyrics,'')) FROM tracks t
 LEFT JOIN track_lyrics l ON l.track_id=t.id WHERE t.id=$1 AND t.owner_id=$2 AND t.removed_at IS NULL`, id(r), uid(r))
}

func (s *Service) saveLyrics(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Lyrics string `json:"lyrics"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&in) != nil || decoder.Decode(new(any)) != io.EOF {
		httpx.Error(w, 400, "Invalid lyrics request.")
		return
	}
	source := strings.TrimSpace(strings.TrimPrefix(in.Lyrics, "\ufeff"))
	if _, _, err := parseLyrics(source); err != nil {
		httpx.Error(w, 400, err.Error())
		return
	}
	var saved int64
	err := s.db.WriteRow(r.Context(), `INSERT INTO track_lyrics(track_id,lyrics)
 SELECT id,$3 FROM tracks WHERE id=$1 AND owner_id=$2 AND removed_at IS NULL
 ON DUPLICATE KEY UPDATE lyrics=$3`, `SELECT track_id FROM track_lyrics WHERE track_id=$1`, id(r), uid(r), source).Scan(&saved)
	respond(w, 200, map[string]int64{"track_id": saved}, err)
}
