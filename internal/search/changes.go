package search

import (
	"context"
	"encoding/json"
	"time"

	storedb "musicapp/internal/platform/mysqlstore"
)

type change struct {
	Kind     string `json:"kind"`
	ID       int64  `json:"id"`
	Revision int64  `json:"revision"`
}

// A single API reconciler runs per deployment. Never hold a DB lock while
// waiting on Meilisearch. Replaying an unacknowledged batch is idempotent.
func (m *meili) drain(ctx context.Context, db *storedb.Pool) (bool, error) {
	const batch = 500
	rows, err := db.Query(ctx, "SELECT kind,entity_id,revision FROM search_changes ORDER BY queued_at,kind,entity_id LIMIT $1", batch)
	if err != nil {
		return false, err
	}
	jobs, err := storedb.CollectRows(rows, storedb.RowToStructByPos[change])
	if err != nil || len(jobs) == 0 {
		return false, err
	}
	for _, idx := range indexes {
		var ids []int64
		removed := make(map[int64]document)
		for _, job := range jobs {
			if job.Kind == idx.name {
				ids = append(ids, job.ID)
				removed[job.ID] = document{}
			}
		}
		if len(ids) == 0 {
			continue
		}
		where := " WHERE "
		if idx.name == "albums" {
			where = " AND "
		}
		rows, err := db.Query(ctx, idx.sql+where+idx.id+` IN (SELECT j.id FROM JSON_TABLE($1,'$[*]' COLUMNS(id BIGINT PATH '$')) j)`, ids)
		if err != nil {
			return false, err
		}
		docs, err := storedb.CollectRows(rows, storedb.RowToStructByPos[document])
		if err != nil {
			return false, err
		}
		for _, d := range docs {
			delete(removed, d.ID)
		}
		if err := m.apply(ctx, "/indexes/"+idx.name+"/documents", removed, docs); err != nil {
			return false, err
		}
	}
	return len(jobs) == batch, acknowledge(ctx, db, jobs)
}

func acknowledge(ctx context.Context, db *storedb.Pool, jobs []change) error {
	payload, err := json.Marshal(jobs)
	if err != nil {
		return err
	}
	_, err = db.Exec(ctx, `DELETE c FROM search_changes c JOIN JSON_TABLE($1,'$[*]' COLUMNS(
        kind VARCHAR(16) PATH '$.kind', entity_id BIGINT PATH '$.id', revision BIGINT PATH '$.revision'
    )) j ON c.kind=CAST(j.kind AS BINARY) AND c.entity_id=j.entity_id AND c.revision=j.revision`, string(payload))
	return err
}

// Status exposes a bounded dependency probe and aggregate counters only.
func (s *Service) Status(ctx context.Context) map[string]any {
	status := map[string]any{"configured": s.meili != nil, "mysql_queries": s.mysqlSearches.Load(), "meili_queries": s.meiliSearches.Load(), "lookup_failures": s.lookupFailures.Load()}
	if m := s.meili; m != nil {
		var health struct{ Status string }
		probe, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
		defer cancel()
		reachable := m.request(probe, "GET", "/health", nil, &health) == nil && health.Status == "available"
		status["reachable"] = reachable
		status["ready"] = reachable && m.ready.Load()
		status["last_poll_unix"] = m.lastSync.Load()
		status["sync_failures"] = m.syncFailures.Load()
		var pending, age int64
		if s.db.QueryRow(ctx, `SELECT COUNT(*),COALESCE(TIMESTAMPDIFF(SECOND,MIN(queued_at),now(6)),0) FROM search_changes`).Scan(&pending, &age) == nil {
			status["pending"] = pending
			status["oldest_pending_seconds"] = age
		}
	}
	return status
}
