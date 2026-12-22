package trackinfo

// Select the latest play per track before pagination so a song cannot appear
// multiple times across pages of recently played music.
const recentPlays = `SELECT id,track_id,played_at,seconds_listened FROM (SELECT *,ROW_NUMBER() OVER(PARTITION BY track_id ORDER BY played_at DESC,id DESC) AS rn FROM plays WHERE user_id=$1) numbered WHERE rn=1`
const allPlays = `SELECT id,track_id,played_at,seconds_listened FROM plays WHERE user_id=$1`

const Recent = historyStart + recentPlays + historyEnd
const History = historyStart + allPlays + historyEnd
const historyStart = `SELECT JSON_MERGE_PRESERVE(` + Card + `,JSON_OBJECT('play_id',p.id,'played_at',DATE_FORMAT(p.played_at,'%Y-%m-%dT%H:%i:%s.%fZ'),
 'seconds_listened',p.seconds_listened))
 FROM (`
const historyEnd = `) p JOIN published_tracks t ON t.id=p.track_id
 ORDER BY p.played_at DESC,p.id DESC LIMIT $2 OFFSET $3`
