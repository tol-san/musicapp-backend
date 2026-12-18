package catalog

import (
	"net/http"

	"musicapp/internal/platform/httpx"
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
	err := s.db.QueryRow(r.Context(), `WITH song AS (
 SELECT id,duration_sec FROM published_tracks WHERE id=$2 FOR SHARE
 ), saved AS (
 INSERT INTO playback_state(user_id,track_id,position_ms,shuffle_enabled,repeat_mode)
 SELECT $1,id,$3,coalesce($4::boolean,false),coalesce($5::text,'off') FROM song
 WHERE $3::bigint<=duration_sec::bigint*1000
 ON CONFLICT(user_id) DO UPDATE SET track_id=excluded.track_id,position_ms=excluded.position_ms,
 shuffle_enabled=coalesce($4,playback_state.shuffle_enabled),repeat_mode=coalesce($5,playback_state.repeat_mode)
 RETURNING 1)
 SELECT EXISTS(SELECT FROM saved) FROM song`, uid(r), in.Track, *in.Position, in.Shuffle, in.Repeat).Scan(&saved)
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
	s.one(w, r, `SELECT jsonb_build_object('track_id',p.track_id,'position_ms',p.position_ms,
 'shuffle_enabled',p.shuffle_enabled,'repeat_mode',p.repeat_mode,'updated_at',p.updated_at,
 'track',`+trackinfo.Card+`) FROM playback_state p JOIN published_tracks t ON t.id=p.track_id
 WHERE p.user_id=$1`, uid(r))
}
