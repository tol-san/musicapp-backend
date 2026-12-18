package trackinfo

// Select the latest play per track before pagination so a song cannot appear
// multiple times across pages of recently played music.
const recentPlays = `SELECT DISTINCT ON (track_id) id,track_id,played_at,seconds_listened
 FROM plays WHERE user_id=$1 ORDER BY track_id,played_at DESC,id DESC`
const allPlays = `SELECT id,track_id,played_at,seconds_listened FROM plays WHERE user_id=$1`

const Recent = historyStart + recentPlays + historyEnd
const History = historyStart + allPlays + historyEnd
const historyStart = `SELECT ` + Card + ` || jsonb_build_object('play_id',p.id,'played_at',p.played_at,
 'seconds_listened',p.seconds_listened)
 FROM (`
const historyEnd = `) p JOIN published_tracks t ON t.id=p.track_id
 ORDER BY p.played_at DESC,p.id DESC LIMIT $2 OFFSET $3`
