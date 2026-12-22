-- The same rolling 24-hour windows as the dashboard. One statement keeps
-- the two periods, daily series and country counts on the same snapshot.
WITH RECURSIVE bounds AS (
  SELECT now(6) AS finish, now(6)-INTERVAL $2 DAY AS start_at,
         now(6)-INTERVAL ($2*2) DAY AS previous_at,
         (SELECT started_at FROM engagement_history WHERE singleton) AS tracked_since
), artist AS (
  SELECT id FROM artists WHERE owner_id=$1
), owned AS (
  SELECT id FROM tracks WHERE owner_id=$1 AND removed_at IS NULL
), events AS (
  SELECT p.user_id, p.country_code, p.played_at >= b.start_at AS recent,
         TIMESTAMPADD(DAY,TIMESTAMPDIFF(DAY,b.start_at,p.played_at),b.start_at) AS bucket
  FROM plays p JOIN owned t ON t.id=p.track_id CROSS JOIN bounds b
  WHERE p.played_at>=b.previous_at AND p.played_at<b.finish
), changes AS (
  SELECT c.changed_at,c.delta AS followers,0 AS likes
  FROM engagement_changes c JOIN artist a ON a.id=c.artist_id CROSS JOIN bounds b
  WHERE c.changed_at>=b.previous_at AND c.changed_at<b.finish
  UNION ALL
  SELECT c.changed_at,0,c.delta
  FROM engagement_changes c JOIN owned t ON t.id=c.track_id CROSS JOIN bounds b
  WHERE c.changed_at>=b.previous_at AND c.changed_at<b.finish
), periods AS (
  SELECT recent, count(*) AS plays, count(DISTINCT user_id) AS unique_listeners
  FROM events GROUP BY recent
), engagement AS (
  SELECT changed_at>=b.start_at AS recent, sum(followers) AS follower_change, sum(likes) AS like_change
  FROM changes CROSS JOIN bounds b GROUP BY 1
), summary AS (
  SELECT r.recent, coalesce(p.plays,0) AS plays, coalesce(p.unique_listeners,0) AS unique_listeners,
         coalesce(e.follower_change,0) AS follower_change, coalesce(e.like_change,0) AS like_change
  FROM (SELECT true recent UNION ALL SELECT false) r
  LEFT JOIN periods p USING(recent) LEFT JOIN engagement e USING(recent)
), daily_plays AS (
  SELECT bucket,count(*) AS plays,count(DISTINCT user_id) AS unique_listeners
  FROM events WHERE recent GROUP BY bucket
), daily_changes AS (
  SELECT TIMESTAMPADD(DAY,TIMESTAMPDIFF(DAY,b.start_at,changed_at),b.start_at) AS bucket,
         sum(followers) AS follower_change,sum(likes) AS like_change
  FROM changes CROSS JOIN bounds b WHERE changed_at>=b.start_at GROUP BY 1
), buckets AS (SELECT start_at bucket,finish FROM bounds UNION ALL SELECT bucket+INTERVAL 1 DAY,finish FROM buckets WHERE bucket+INTERVAL 1 DAY<finish), daily AS (
  SELECT bucket AS starts_at,coalesce(plays,0) AS plays,coalesce(unique_listeners,0) AS unique_listeners,
         coalesce(follower_change,0) AS follower_change,coalesce(like_change,0) AS like_change,
         bucket>=b.tracked_since AS engagement_complete
  FROM bounds b CROSS JOIN buckets g
  LEFT JOIN daily_plays USING(bucket) LEFT JOIN daily_changes USING(bucket)
), countries AS (
  SELECT country_code,count(*) AS plays,count(DISTINCT user_id) AS unique_listeners
  FROM events WHERE recent AND country_code IS NOT NULL
  GROUP BY country_code HAVING count(DISTINCT user_id)>=5
)
SELECT JSON_OBJECT(
  'days',$2,'starts_at',b.start_at,'ends_at',b.finish,'previous_starts_at',b.previous_at,
  'engagement_tracked_since',b.tracked_since,
  'current',JSON_OBJECT('plays',c.plays,'unique_listeners',c.unique_listeners,'follower_change',c.follower_change,'like_change',c.like_change),'previous',JSON_OBJECT('plays',p.plays,'unique_listeners',p.unique_listeners,'follower_change',p.follower_change,'like_change',p.like_change),
  'change',JSON_OBJECT('plays',CAST(c.plays AS SIGNED)-CAST(p.plays AS SIGNED),'unique_listeners',CAST(c.unique_listeners AS SIGNED)-CAST(p.unique_listeners AS SIGNED),
    'follower_change',CASE WHEN b.tracked_since<=b.previous_at THEN c.follower_change-p.follower_change END,
    'like_change',CASE WHEN b.tracked_since<=b.previous_at THEN c.like_change-p.like_change END),
  'daily',(SELECT CAST(CONCAT('[',GROUP_CONCAT(JSON_OBJECT('starts_at',DATE_FORMAT(d.starts_at,'%Y-%m-%dT%H:%i:%s.%fZ'),'plays',d.plays,'unique_listeners',d.unique_listeners,'follower_change',d.follower_change,'like_change',d.like_change,'engagement_complete',CAST(IF(d.engagement_complete,'true','false') AS JSON)) ORDER BY starts_at),']') AS JSON) FROM daily d),
  'countries',coalesce((SELECT CAST(CONCAT('[',GROUP_CONCAT(JSON_OBJECT('country_code',m.country_code,'plays',m.plays,'unique_listeners',m.unique_listeners) ORDER BY unique_listeners DESC,country_code),']') AS JSON) FROM countries m),JSON_ARRAY())
) FROM artist CROSS JOIN bounds b CROSS JOIN summary c CROSS JOIN summary p
WHERE c.recent AND NOT p.recent
