// Package trackinfo defines the listener-facing JSON shared by catalog, library,
// history and search queries. Never serialize the raw tracks row (storage keys).
package trackinfo

// Card expects a visible track aliased as t and the viewer's user ID as $1.
// Correlated aggregates keep one row per track, including singles with no tags.
const Card = `JSON_MERGE_PRESERVE(JSON_OBJECT(
 'id',t.id,'title',t.title,'description',t.description,'duration_sec',t.duration_sec,
 'status',t.status,'visibility',t.visibility,'published_at',DATE_FORMAT(t.published_at,'%Y-%m-%dT%H:%i:%s.%fZ'),'created_at',DATE_FORMAT(t.created_at,'%Y-%m-%dT%H:%i:%s.%fZ'),
 'album_id',t.album_id,'track_number',t.track_number,
 'album',(SELECT JSON_OBJECT('id',a.id,'title',a.title,'artist_id',a.artist_id,
          'cover_url',a.cover_url,'release_date',a.release_date) FROM albums a WHERE a.id=t.album_id),
 'cover_url',coalesce(t.cover_url,(SELECT cover_url FROM albums WHERE id=t.album_id)),
 'release_date',coalesce(t.release_date,(SELECT release_date FROM albums WHERE id=t.album_id)),
 'language_code',t.language_code,'country_code',t.country_code,'is_explicit',CAST(IF(t.is_explicit IS NULL,NULL,IF(t.is_explicit,'true','false')) AS JSON),
 'genres',coalesce((SELECT CAST(CONCAT('[',GROUP_CONCAT(JSON_OBJECT('id',g.id,'name',g.name) ORDER BY g.name,g.id),']') AS JSON)
    FROM track_genres tg JOIN genres g ON g.id=tg.genre_id WHERE tg.track_id=t.id),JSON_ARRAY()),
 'moods',coalesce((SELECT CAST(CONCAT('[',GROUP_CONCAT(JSON_OBJECT('id',m.id,'name',m.name) ORDER BY m.name,m.id),']') AS JSON)
    FROM track_moods tm JOIN moods m ON m.id=tm.mood_id WHERE tm.track_id=t.id),JSON_ARRAY()),
 'is_liked',CAST(IF(EXISTS(SELECT 1 FROM liked_tracks l WHERE l.user_id=$1 AND l.track_id=t.id),'true','false') AS JSON)
), (SELECT JSON_OBJECT(
 'artists',coalesce(GROUP_CONCAT(a.name ORDER BY ta.role='main' DESC,a.name,a.id SEPARATOR ', '),''),
 'artist_details',coalesce(CAST(CONCAT('[',GROUP_CONCAT(JSON_OBJECT('id',a.id,'name',a.name,'username',a.username,
     'image_url',a.image_url,'role',ta.role) ORDER BY ta.role='main' DESC,a.name,a.id),']') AS JSON),JSON_ARRAY()))
 FROM track_artists ta JOIN artists a ON a.id=ta.artist_id WHERE ta.track_id=t.id))`
