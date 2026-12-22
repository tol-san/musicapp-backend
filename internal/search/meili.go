package search

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	storedb "musicapp/internal/platform/mysqlstore"
)

const albumVisibility = "al.published_at IS NOT NULL AND (ar.owner_id IS NULL OR EXISTS (SELECT 1 FROM published_tracks WHERE album_id=al.id))"

var indexes = []struct{ name, sql string }{
	{"tracks", `SELECT t.id,t.title,COALESCE((SELECT GROUP_CONCAT(a.name ORDER BY a.id SEPARATOR ', ') FROM track_artists ta JOIN artists a ON a.id=ta.artist_id WHERE ta.track_id=t.id),''),COALESCE(al.title,'') FROM published_tracks t LEFT JOIN albums al ON al.id=t.album_id`},
	{"artists", "SELECT id,name,'','' FROM artists"},
	{"albums", "SELECT al.id,al.title,ar.name,'' FROM albums al JOIN artists ar ON ar.id=al.artist_id WHERE " + albumVisibility},
}

type document struct {
	ID     int64  `json:"id"`
	Title  string `json:"title"`
	Artist string `json:"artist"`
	Album  string `json:"album"`
}

type meili struct {
	client   http.Client
	url, key string
	ready    atomic.Bool
}

// StartMeili runs one reconciler in the single API container. Until all
// indexing tasks succeed, searches continue to use MySQL.
func (s *Service) StartMeili(ctx context.Context, url, key string) {
	m := &meili{url: strings.TrimRight(url, "/"), key: key}
	s.meili = m
	go func() {
		for ctx.Err() == nil {
			run, cancel := context.WithTimeout(ctx, 2*time.Minute)
			err := m.sync(run, s.db)
			cancel()
			if err != nil {
				m.ready.Store(false)
				slog.Warn("search sync failed, using MySQL", "err", err)
			} else if !m.ready.Swap(true) {
				slog.Info("Meilisearch indexes ready")
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(30 * time.Second):
			}
		}
	}()
}

func (m *meili) request(ctx context.Context, method, path string, in, out any) error {
	var body bytes.Buffer
	if in != nil {
		if err := json.NewEncoder(&body).Encode(in); err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, m.url+path, &body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+m.key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := m.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		var e struct{ Code string }
		_ = json.NewDecoder(resp.Body).Decode(&e)
		if e.Code == "index_not_found" && method == "GET" && strings.Contains(path, "/documents?") {
			return nil
		}
		return fmt.Errorf("meilisearch %s: %d %s", path, resp.StatusCode, e.Code)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func (m *meili) submit(ctx context.Context, path string, data any) error {
	var task struct{ TaskUID int64 }
	if err := m.request(ctx, "POST", path, data, &task); err != nil {
		return err
	}
	for {
		var result struct{ Status string }
		if err := m.request(ctx, "GET", fmt.Sprintf("/tasks/%d", task.TaskUID), nil, &result); err != nil {
			return err
		}
		switch result.Status {
		case "succeeded":
			return nil
		case "enqueued", "processing":
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(150 * time.Millisecond):
			}
		default:
			return fmt.Errorf("meilisearch task %d: %s", task.TaskUID, result.Status)
		}
	}
}

// Compare small test catalogs in memory, writing only changed documents.
// Reading the persisted index also repairs missed deletes after a restart.
func (m *meili) sync(ctx context.Context, db *storedb.Pool) error {
	for _, idx := range indexes {
		rows, err := db.Query(ctx, idx.sql)
		if err != nil {
			return err
		}
		docs, err := storedb.CollectRows(rows, storedb.RowToStructByPos[document])
		if err != nil {
			return err
		}
		if err = m.reconcile(ctx, idx.name, docs); err != nil {
			return err
		}
	}
	return nil
}

func (m *meili) reconcile(ctx context.Context, name string, docs []document) error {
	path := "/indexes/" + name + "/documents"
	old := map[int64]document{}
	for offset := 0; ; {
		var page struct {
			Results []document
			Total   int
		}
		if err := m.request(ctx, "GET", fmt.Sprintf("%s?limit=1000&offset=%d", path, offset), nil, &page); err != nil {
			return err
		}
		// A missing index must be created even for an empty category.
		if page.Results == nil {
			if err := m.submit(ctx, "/indexes", map[string]string{"uid": name, "primaryKey": "id"}); err != nil {
				return err
			}
			break
		}
		for _, d := range page.Results {
			old[d.ID] = d
		}
		offset += len(page.Results)
		if offset >= page.Total || len(page.Results) == 0 {
			break
		}
	}
	var changed []document
	for _, d := range docs {
		if old[d.ID] != d {
			changed = append(changed, d)
		}
		delete(old, d.ID)
	}
	if len(old) > 0 {
		ids := make([]int64, 0, len(old))
		for id := range old {
			ids = append(ids, id)
		}
		if err := m.submit(ctx, path+"/delete-batch", ids); err != nil {
			return err
		}
	}
	for len(changed) > 0 {
		n := min(len(changed), 500)
		if err := m.submit(ctx, path, changed[:n]); err != nil {
			return err
		}
		changed = changed[n:]
	}
	return nil
}

func (m *meili) lookup(ctx context.Context, q string, limit int) ([3][]int64, error) {
	var ids [3][]int64
	queries := make([]map[string]any, 0, len(indexes))
	for _, idx := range indexes {
		queries = append(queries, map[string]any{"indexUid": idx.name, "q": q, "limit": limit, "attributesToRetrieve": []string{"id"}, "attributesToSearchOn": []string{"title", "artist", "album"}})
	}
	var response struct {
		Results []struct {
			IndexUID string
			Hits     []struct{ ID int64 }
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
	defer cancel()
	if err := m.request(ctx, "POST", "/multi-search", map[string]any{"queries": queries}, &response); err != nil {
		return ids, err
	}
	if len(response.Results) != len(ids) {
		return ids, fmt.Errorf("incomplete multi-search")
	}
	for i, r := range response.Results {
		if r.IndexUID != indexes[i].name || r.Hits == nil {
			return ids, fmt.Errorf("invalid search result")
		}
		ids[i] = make([]int64, 0, len(r.Hits))
		for _, hit := range r.Hits {
			ids[i] = append(ids[i], hit.ID)
		}
	}
	return ids, nil
}
