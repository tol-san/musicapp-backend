package catalog

import (
	"net/http"

	"musicapp/internal/platform/httpx"
	storedb "musicapp/internal/platform/mysqlstore"
	"musicapp/internal/trackinfo"
)

func (s *Service) savePlayback(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Track    int64   `json:"track_id"`
		Position *int64  `json:"position_ms"`
		Shuffle  *bool   `json:"shuffle_enabled"`
		Repeat   *string `json:"repeat_mode"`
	}
	if !decodePatch(r, &in) || in.Track <= 0 || in.Position == nil || *in.Position < 0 ||
		(in.Repeat != nil && *in.Repeat != "off" && *in.Repeat != "one" && *in.Repeat != "all") {
		httpx.Error(w, 400, "provide track_id, nonnegative position_ms and valid playback settings")
		return
	}
	// Lock the track for this statement so unpublishing cannot race the visibility check.
	var saved bool
	err := storedb.BeginFunc(r.Context(), s.db, func(tx storedb.Tx) error {
		var duration int64
		if err := tx.QueryRow(r.Context(), "SELECT duration_sec FROM published_tracks WHERE id=$1 FOR SHARE", in.Track).Scan(&duration); err != nil {
			return err
		}
		if *in.Position > duration*1000 {
			return nil
		}
		saved = true
		_, err := tx.Exec(r.Context(), `INSERT INTO playback_state(user_id,track_id,position_ms,shuffle_enabled,repeat_mode)
 VALUES($1,$2,$3,coalesce($4,false),coalesce($5,'off'))
 ON DUPLICATE KEY UPDATE track_id=$2, position_ms=$3,shuffle_enabled=coalesce($4,shuffle_enabled),repeat_mode=coalesce($5,repeat_mode)`, uid(r), in.Track, *in.Position, in.Shuffle, in.Repeat)
		return err
	})
	if err != nil {
		respond(w, 0, nil, err)
		return
	}
	if !saved {
		httpx.Error(w, 400, "position_ms exceeds track duration")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) playback(w http.ResponseWriter, r *http.Request) {
	s.one(w, r, `SELECT JSON_OBJECT('track_id',p.track_id,'position_ms',p.position_ms,
 'shuffle_enabled',CAST(IF(p.shuffle_enabled,'true','false') AS JSON),'repeat_mode',p.repeat_mode,'updated_at',DATE_FORMAT(p.updated_at,'%Y-%m-%dT%H:%i:%s.%fZ'),
 'track',`+trackinfo.Card+`) FROM playback_state p JOIN published_tracks t ON t.id=p.track_id
 WHERE p.user_id=$1`, uid(r))
}
