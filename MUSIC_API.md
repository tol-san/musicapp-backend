# Music uploads and playback

Run the Go services from the backend directory in three terminals.

```sh
make run-api
make run-worker
make run-media
```

The development media server is a separate process bound to loopback. Use a MySQL 8.4 database and the MySQL driver DSN from `.env.example`. For native Go processes set the host to your local MySQL address. Compose uses `mysql:3306`. Use `make migrate` with a schema administrator for initial trigger creation. FFmpeg and ffprobe must be on the worker's PATH. The existing authentication configuration still needs a working email provider or Google login.

## Listener profile

Apply Goose migration `0004_listener_profiles.sql` before deploying this API. These authenticated routes act only on the current listener. They do not create or change an artist. Creator Studio continues to use `/me/artist`.

| Request | Contract |
|---|---|
| GET /me | Returns `id`, `email`, nullable `display_name`, `bio` and nullable `avatar_url`. Sign-in responses include the same fields in `user`. |
| PATCH /me | Send one or both of `display_name` (1–100 characters, single line) and `bio` (up to 500 characters). An empty bio clears it. Returns the updated listener. |
| PUT /me/avatar | Send raw JPEG or PNG bytes up to 5 MiB, 4096 pixels per side and 8 megapixels. Returns the new `avatar_url`. Images are re-encoded as JPEG and served by the configured media CDN. |
| DELETE /me/avatar | Clears the photo and returns `{"avatar_url":null}`. Repeating the request is safe. |

## Client flow

Send `Authorization: Bearer <session>` only to the Go API. Send JSON to the API and raw file bytes to storage.

| Step | Request | Body or result |
| --- | --- | --- |
| 1 | GET /me/artist | 404 if the account has no profile |
| 2 | POST /artists | `{"name":"Jay Music","username":"jaymusic","bio":""}` once per verified account |
| 3 | POST /albums | Optional. Send `{"title":"First album"}`. GET /me/albums lists your albums |
| 4 | POST /uploads | `{"content_type":"audio/mpeg","size":5242880}` with the exact byte count |
| 5 | PUT to upload_url | Send every header returned in `headers` plus the exact Content-Length. No app token or multipart wrapper |
| 6 | POST /tracks | `{"upload_id":"<ticket>","title":"First song","description":"","rights_confirmed":true}`. Optional album_id and track_number |
| 7 | GET /tracks/{id} | Poll until status is ready or failed. GET /me/tracks lists your uploads |
| 8 | GET /tracks/{id}/stream | Returns `{"url":"https://…/master.m3u8","expires_at":"…"}`. Give url directly to the HLS player |
| 9 | POST /tracks/{id}/publish | Makes a ready track discoverable and playable by other authenticated users |
| 10 | POST /tracks/{id}/unpublish | Returns the track to private access |
| 11 | DELETE /tracks/{id} | Removes your track. An admin can use DELETE /admin/tracks/{id} |

The old admin payload with a storage key and artist ID is replaced by upload_id. The API derives the uploader and main artist from the session. A ticket can register one track. Retry POST /tracks with the same upload_id if the registration response is lost. The PUT is create-only. If the PUT response is lost, try registration before requesting another ticket.

Private tracks support owner previews once ready. An unavailable private track returns 404 to other accounts. Processing tracks return 409 to their owner on playback or publishing. Removing or unpublishing stops new listener URLs immediately. Any previously issued URL is a bearer credential valid for up to 30 minutes. Keep it out of logs and refresh it through the API on expiry.

Limits per creator are two pending tickets, ten tickets per rolling 24 hours and 1 GiB of original files including reservations. Each ticket expires in 15 minutes. Files must be at most 200 MiB and 15 minutes long. MP3, WAV, FLAC, M4A, AAC and Ogg are supported. The worker checks for audio before generating 64, 128 and 256 kbps AAC HLS. Existing records from before migration 7 retain their public catalog behavior and have no assigned creator.

### Upload recovery

- Use `DELETE /uploads/{upload_id}` to cancel your unregistered ticket (204). Repeating cancellation is safe. A registered or unknown ticket returns 404. If the registration response was lost, check `GET /me/tracks` or repeat registration with the same ticket. Cancellation frees a pending slot immediately and still counts toward the daily limit.
- Processing automatically retries transient errors up to five total attempts for new jobs. Invalid media fails immediately. MySQL job leases expire after 20 minutes so another worker can retry stalled jobs. The cleanup worker also checks for missing jobs after 20 minutes of inactivity and requeues once per processing cycle.
- Use `POST /tracks/{id}/retry` on your failed track (202) to process the same original again. Active jobs cannot be duplicated (409). To replace invalid audio, delete the failed track using `DELETE /tracks/{id}?only_failed=true` and upload a corrected file.
- Every 15 minutes the worker removes terminal failures at least 24 hours old. Existing failures receive a fresh 24-hour window on migration. Cancelled or abandoned tickets wait at least one hour after signed URL expiry. Manually removed tracks normally wait one hour after both removal and expiry.
- Quota is released only after the original and all generated HLS files are deleted. Storage errors are retried on later sweeps. After 30 days the worker prunes cleaned upload records and removed, never-ready tracks without plays or reports. It preserves previously playable catalog history.

## Deployment

- Keep both R2 buckets private. Disable direct public bucket URLs and any route that bypasses the Worker. The Go worker needs read, write, list and delete access for cleanup. The API requires access to sign PUT requests and inspect objects.
- For local development set MEDIA_CDN_URL to http://127.0.0.1:9081 and MEDIA_SIGNING_SECRET to a random secret of at least 32 ASCII characters. Loopback URLs are for clients on the same machine.
- For production copy edge/wrangler.toml.example to edge/wrangler.toml and set the MEDIA binding to the processed bucket. In edge, set the Worker secret with `wrangler secret put MEDIA_SIGNING_SECRET` and deploy with `wrangler deploy`. Use a new production secret, shared only with the API. Set MEDIA_CDN_URL to the HTTPS Worker origin without a path and restart the API. Set neither variable to disable streaming (503).
- The Worker checks the signed path on every manifest and segment. Preserve relative paths when generating HLS. Do not cache a response before verifying the signature. No audio goes through the Go API.
- Apply the migration and upgrade the API and worker together. Do not run the old API against a catalog containing private tracks because its search ignores visibility.

## Verification

`go test ./...`, `go vet ./...` and `node --test edge/worker.test.mjs` run local checks. The full upload test additionally requires a **disposable** migrated MySQL database, Node 24, FFmpeg and a disposable S3-compatible endpoint with credentials localtest/localtestonly. It runs MySQL transcode jobs and cleanup on the supplied test database.

```sh
MEDIA_TEST_DATABASE_URL="$TEST_DATABASE_URL" MEDIA_TEST_ENDPOINT=http://127.0.0.1:59089 go test -count=1 -v ./internal/media
```

The test uploads synthetic audio, checks cross-account access and duplicate requests, runs the real worker, and decodes HLS through the edge handler with a local R2 binding substitute.

## Redis and listener activity

Start local Redis with `docker start musicapp-dev-redis` if stopped. The API checks Redis at startup and defaults to `redis://127.0.0.1:6379/0`. For a fresh development setup use the following command and run `make migrate` through migration 0005.

```sh
docker run -d --name musicapp-dev-redis -p 127.0.0.1:6379:6379 redis:7-alpine redis-server --save '' --appendonly no --maxmemory 128mb --maxmemory-policy noeviction
```

Compose provides a private Redis service for the API. Keep it isolated because it holds rate limits and listener activity keys. Use a dedicated database and a TLS Redis URL for remote connections. Behind a reverse proxy set TRUSTED_PROXY_CIDR to its exact source network only if the proxy overwrites X-Real-IP. Otherwise the API uses the peer address and clients behind one proxy share its limits.

All five routes below require a session.

| Route | Behavior |
|---|---|
| POST /plays | Send `{"track_id":1,"seconds_listened":30}` once the listener reaches 30 seconds or half the duration, whichever comes first. Only published tracks qualify. A short play returns 422. A duplicate returns 200 with `{"counted":false}`. |
| POST /reports | Send `{"track_id":1,"reason":"Incorrect attribution"}`. Returns 201 once per user and published track, then 409. |
| GET /tracks/top | Up to 50 published tracks ordered by all-time plays |
| GET /tracks/trending | Up to 50 published tracks ordered by plays in the last 24 hours. Use ?country=KH for Cambodia. |
| GET /artists/{id} | Artist profile with up to 50 most recently published tracks. Includes `monthly_listeners` (distinct listeners over the rolling past 28 days on currently published credited tracks), `track_count`, `first_release_year` (earliest credited release or publication year), and `album_count` (published albums with visible tracks). |

Redis suppresses repeat plays for five minutes per listener and track. A MySQL transaction serializes cache misses for that pair so a Redis restart cannot double-count them. The listening duration is reported by the client. It is not independent proof of playback.

Each protected request validates its token hash against the indexed MySQL session row. Legacy Redis session values are ignored. Logout and password reset revoke sessions in MySQL. A missing, expired or revoked token returns 401. A session lookup error returns 503 with Retry-After and clients should keep the current credentials. Do not mix old and new API replicas during rollout because older versions can trust cached sessions for 60 seconds. Chart and artist rankings are cached for 60 seconds. Concurrent misses share an in-flight query for the same ranking and cache generation. Each read checks visibility and loads current track details and likes for the signed-in listener. Publish, unpublish and removal retire the current catalog cache. Playback authorization always checks the database.

| Redis rate limit | Default |
|---|---|
| Signup start / finish per IP | 10 / 15 per hour |
| Google authentication per IP | 60 per hour |
| Code requests per IP | 30 per hour across purposes |
| Code requests per normalized address | 5 per hour per purpose, plus the existing database limit of 5 codes per hour overall |
| Code verification and reset submissions per IP | 60 per 15 minutes |
| Upload ticket requests per account | 10 per minute in addition to upload quotas |
| Report attempts per account | 5 per hour |
| Valid search requests per account | 120 per minute |

Attempts include invalid requests. Fixed windows start on the first request. Rate-limited requests return 429 with Retry-After in seconds. Redis restarts clear counters. During a Redis outage after startup, session checks and logout continue through MySQL. Catalog rankings and play counting fall back to MySQL. Rate-limited actions including search return 503 until Redis recovers. Monitor Redis memory and availability.

To run the Redis integration tests use an isolated Redis database and migrated disposable MySQL database.

```sh
TEST_REDIS_URL=redis://127.0.0.1:6379/15 ACTIVITY_TEST_DATABASE_URL="$TEST_DATABASE_URL" SIGNUP_TEST_DATABASE_URL="$TEST_DATABASE_URL" go test -count=1 ./internal/analytics ./internal/auth
```

## Playlists and liked songs

Apply all migrations before starting the API. All routes require a bearer session. Playlists default to private. Other signed-in users can view a public playlist by ID. Only the owner can change it. Inaccessible playlists return 404.

| Method and path | Request and response |
|---|---|
| POST /playlists | Send `{"name":"Road trip","is_public":false}`. Returns 201 and playlist metadata. Names must contain 1–120 characters after trimming. |
| GET /me/playlists | Returns your playlists ordered by most recently updated. |
| GET /playlists/{id} | Returns metadata, is_owner and an ordered tracks array. |
| PATCH /playlists/{id} | Send name, is_public or both. Returns updated metadata. |
| DELETE /playlists/{id} | Deletes the playlist and its entries. Songs and likes are unaffected. |
| POST /playlists/{id}/tracks | Send `{"track_id":42}` to append. Duplicate entries return 409. |
| DELETE /playlists/{id}/tracks/{track_id} | Removes the entry and closes the gap in the order. |
| PUT /playlists/{id}/tracks/order | Send `{"track_ids":[42,17,9]}` with every currently visible ID exactly once. Invalid orders return 400 without changes. |
| POST /tracks/{id}/like | Likes a song. Repeating the call keeps the original timestamp. |
| DELETE /tracks/{id}/like | Removes a like. Safe to repeat. |
| GET /me/liked-tracks | Returns the current user's liked songs, newest first, including liked_at. |

Successful deletes, track additions, reorders and likes return 204 with no body. Track summaries include id, title, artists, album_id and duration_sec. Only published songs are available. Unpublishing hides existing entries and likes until republication. Reordering keeps the slots of hidden songs.

Run `LIBRARY_TEST_DATABASE_URL="$TEST_DATABASE_URL" go test -count=1 ./internal/playlists` with a disposable migrated MySQL database.

## Social and discovery

Apply all migrations. These routes require a bearer session. All four list endpoints return JSON arrays and accept `limit` (1–100, default 20) and `offset` (nonnegative, default 0).

| Route | Behavior |
|---|---|
| POST /artists/{id}/follow | Follow an artist. Returns 204 or 404 for an unknown artist. |
| DELETE /artists/{id}/follow | Unfollow an artist. Returns 204. |
| GET /me/following | Followed artists ordered by followed_at, newest first. |
| GET /me/recently-played | One entry per track, ordered by the listener's latest play. |
| GET /me/history | Every counted play by the signed-in listener, newest first. |
| GET /tracks/new-releases | Singles and album tracks ordered by published_at, newest first. |

Follow and unfollow accept no body and are safe to retry. Track lists include only published, ready, nonremoved songs. Listening entries include the track summary, play_id, played_at and seconds_listened. They use the qualified plays stored by POST /plays. New releases include published_at.

Run `DISCOVERY_TEST_DATABASE_URL="$TEST_DATABASE_URL" go test -count=1 ./internal/social` against a disposable migrated MySQL database.

## Creator management

These routes require a bearer session and use the current creator's profile. Apply migrations through version 0005 for the current track responses. A missing or inaccessible resource returns 404.

| Method and route | Request and result |
|---|---|
| PATCH /me/artist | Send any of `{"name":"Jay","username":"jaymusic","bio":"Singer"}`. Returns the profile. A duplicate username returns 409. |
| PUT /me/artist/image | Send raw JPEG or PNG bytes. Returns image_url. |
| PATCH /tracks/{id} | Send any of `{"title":"Night","description":"Live","album_id":3,"track_number":1}`. The album must belong to you. Set album_id to null to detach the track and clear its number. Optional `release_date` (YYYY-MM-DD) overrides album metadata. Null restores inheritance. |
| PATCH /albums/{id} | Send title or release_date in YYYY-MM-DD format, or both. A null release_date clears it. |
| PUT /tracks/{id}/cover | Send raw JPEG or PNG bytes for a track-specific cover that overrides album art. Returns cover_url. |
| PUT /albums/{id}/cover | Send raw JPEG or PNG bytes. Returns cover_url. |
| DELETE /albums/{id} | Returns 204. Tracks remain available as singles and retain their publication state, likes and plays. |
| GET /me/analytics?days=30 | Returns aggregate and per-track plays, unique listeners and listening seconds for the last 1–365 days, default 30. Likes and followers are current totals. Removed tracks are excluded. `tracks` lists all songs and `top_tracks` lists up to five songs with plays, ranked by plays then ID descending. |

Use the image bytes as the PUT body, without multipart encoding. Artwork is public to anyone with its URL. The API accepts up to 5 MiB, 4096 pixels per side and 8 megapixels, then re-encodes as JPEG and stores it in the processed bucket. The limit is 20 artwork attempts per account per hour. Replacement and album deletion trigger best-effort cleanup of previous managed objects. Edge caches can retain images for up to an hour. Deploy the updated Worker for production artwork delivery. Audio remains on the signed HLS path.

### Audience and growth

`GET /me/analytics/audience?days=30` accepts one integer from 1 to 365. Both reports use rolling 24-hour days and exclude removed tracks. Counts reflect qualified plays from `POST /plays`. The reported seconds are measured when the client submits the play and may understate full listening time.

- `current` covers `[starts_at, ends_at)`. `previous` covers `[previous_starts_at, starts_at)`. Each contains `plays`, `unique_listeners`, `follower_change` and `like_change`. Each listener counts once per period across all songs. `change` gives current minus previous in absolute units.
- `daily` contains exactly `days` consecutive 24-hour buckets in chronological order, including zeros. Each row has `starts_at`, the four metrics and `engagement_complete`. Use the returned timestamps for chart labels. Daily unique counts cannot be added to obtain period uniques.
- Follower and like changes are additions minus removals recorded since `engagement_tracked_since` (migration 16). Earlier activity is unknown. Periods and buckets that start before that point include only observed changes. The corresponding comparison fields are null until both periods are complete. Dashboard follower and like totals include existing relationships.
- `countries` contains current-period `country_code`, `plays` and `unique_listeners`, sorted by listener count. The source is the optional listener-reported `country_code` on `POST /plays`. Unknown markets and countries with fewer than five distinct listeners count globally only. A listener may appear in more than one country. No listener IDs are returned.

### Track ordering and release scheduling

Run `make migrate` through version 0005 before starting the upgraded API. Upgrade all API replicas before enabling scheduling. The database stores pending times. The API checks immediately on startup and every 15 seconds, including overdue releases after downtime. No separate cron job is needed. Rolling back migration 16 discards schedules and engagement history.

| Route | Behavior |
|---|---|
| GET /me/albums/{id} | Album timestamps `published_at` and `scheduled_at` are nullable. Both null means Draft. Includes all active tracks in order, even private and processing tracks. Owner track responses here, in /me/tracks and in /tracks/{id} include nullable `scheduled_at`. |
| PUT /albums/{id}/order | Send `{"track_ids":[42,19]}` with every nonremoved track exactly once, up to 9999. Assigns consecutive numbers starting at 1 atomically. Duplicate or invalid IDs return 400. A mismatched set returns 409. |
| PUT /tracks/{id}/schedule | Send `{"scheduled_at":"2030-06-01T18:00:00+07:00"}` with a future RFC3339 time. Replaces a pending schedule. Requires a private, ready track with confirmed rights. |
| POST /albums/{id}/publish | Send `{"track_ids":[42,19]}` with exactly the current private tracks. Use `{"track_ids":[]}` for an album containing only public singles. Publishes the album and private tracks together and clears their schedules (204). Already public tracks are unchanged. A stale selection or any track without ready audio and confirmed rights returns 409 without publishing anything. |
| PUT /albums/{id}/schedule | Send a future `scheduled_at` as for a track. Schedules the album and all current private tracks together, replacing their individual schedules. Already public singles are unchanged. An empty album or any ineligible track returns 409 without changing the batch. Later additions require explicit scheduling. |
| DELETE /tracks/{id}/schedule | Clear the pending time. An already public song stays public. |
| DELETE /albums/{id}/schedule | Clear all pending times on the album, including individual schedules. |

Apply Goose migration `0003_album_releases.sql` before deploying the API. It preserves previously visible albums. New albums start as drafts. Adding a public single leaves it playable without displaying the album until the album is released. Existing individual track schedules do not publish a draft album.

Successful order and schedule writes return 204. Refresh the owner view after a write. Manual publish, unpublish, removal, changing a track’s album and deleting the album clear affected schedules. Changing artwork, titles, track numbers or the display-only release date preserves them. Scheduled tracks remain private until the publication transaction commits. `published_at` records publication time.

Run `go test -count=1 -v ./internal/catalog -run 'TestCreator|TestArtistStudio|TestStudioValidation'` with CREATOR_TEST_DATABASE_URL and MEDIA_TEST_ENDPOINT set to disposable services as described in Verification. The release tests invoke the due publisher, so never use a live database.

## Listener catalog and resume playback

Run `make migrate` through version 0005. All routes require a bearer session. Browse lists use `limit` (1–100, default 20) and `offset` (default 0). Invalid pagination returns 400. Lists return JSON arrays, including `[]` when empty. Only published, ready, nonremoved tracks appear in listener results.

| Method and path | Response |
|---|---|
| GET /tracks | Published tracks, newest publication first. Same ordering as /tracks/new-releases. |
| GET /albums | Published albums with published tracks, newest release date first, undated albums last. Includes artist and public track_count. |
| GET /albums/{id} | Album with its full published tracks array, ordered by track_number then ID. An empty or hidden album returns 404. |
| GET /artists | Artists credited on published tracks, sorted by name. |
| GET /artists/{id}/albums | Published albums belonging to this artist with at least one published track. |
| GET /artists/{id}/top-tracks | Main and featured tracks ranked by all-time qualified plays, then most recent publication. Includes plays. |
| GET /genres | All genres as id and name pairs in alphabetical order. No pagination. |
| GET /moods | All moods as id and name pairs in alphabetical order. No pagination. |
| GET /tracks/{id}/lyrics | Returns `track_id`, `updated_at`, plain `lyrics` and an ordered `lines` array. Missing lyrics and unpublished tracks return 404. |
| GET /me/tracks/{id}/lyrics | Owner only. Returns the editable `lyrics` source with timestamps preserved, or an empty string for a track without lyrics. |
| PUT /me/tracks/{id}/lyrics | Owner only. Send UTF-8 file contents and an extension in `format`, e.g. `{"format":"txt","lyrics":"First line"}`. Legacy clients may omit the format for plain text or LRC, e.g. `{"lyrics":"[00:02.50] First line\n[00:06.125] Second line"}`. Returns the track ID. Invalid input returns 400. |
| GET /tracks/{id}/similar | Other published tracks, ranked by shared artists (4 points each), genres (2), moods (1), and related artists (3 times stored similarity). Ties favor newer publications. An unavailable source returns 404. |
| PUT /me/playback | Saves the current listener's position. Returns 204. |
| GET /me/playback | Saved track_id, position_ms, shuffle_enabled, repeat_mode, updated_at and nested track. Returns 404 if unsaved or no longer playable. |

Track objects preserve the `artists` display string and add `artist_details` with ID, name, username, image URL and credit role. They include `album_id`, nested `album` (null for singles), `duration_sec`, `genres`, `moods`, `language_code`, `country_code`, `is_explicit` and the requesting listener's `is_liked`. Track-level `cover_url` and `release_date` take precedence over album values. Missing tags are empty arrays. Unknown language, dates, artwork and explicit status may be null.

Save a position with `PUT /me/playback` and a JSON body.

```json
{"track_id":42,"position_ms":144000,"shuffle_enabled":false,"repeat_mode":"off"}
```

Both track_id and position_ms are required. Position is measured in milliseconds from zero through track duration. Optional shuffle and repeat settings persist across saves. Defaults are false and off. Repeat accepts off, one or all. Invalid input returns 400 and an unavailable track returns 404. Saving does not count a play. Use `POST /plays` separately and fetch a fresh streaming URL from `GET /tracks/{id}/stream` on resume.

Run the catalog integration test against a freshly migrated disposable database. Set TEST_REDIS_URL for shared ranking cache coverage.

```sh
CATALOG_TEST_DATABASE_URL="$TEST_DATABASE_URL" go test -count=1 -run TestListenerCatalog ./internal/catalog
```

## Home feed and discovery

Apply migrations through 0005 before upgrading the API. All nine endpoints require a bearer session. Use `limit` (1–100, default 20) and zero-based `offset`. Invalid pagination or country syntax returns 400. Individual lists return arrays, including an empty array for no matches.

| Route | Behavior |
|---|---|
| GET /home?country=KH&limit=4&offset=0 | Returns up to four sections, starting at the first section. Country only affects trending. |
| GET /me/top-artists | Artists credited on the listener's played tracks ranked by play count, with followed artists included even before their first play. Includes plays and is_following. |
| GET /me/top-tracks | Listener's most played tracks, with ties ordered by latest play. |
| GET /albums/popular | Albums ranked by total plays of their currently published tracks. |
| GET /artists/popular | Artists ranked by total plays, counting each credited artist once per play. |
| GET /tracks/trending?country=KH | Last 24 hours of qualified plays in the requested market. Omitting country returns global results. Pagination is within the top 50, with 50 returned by default. |
| GET /genres/{id}/tracks | Published tracks in the genre, newest first. Unknown genre returns 404. |
| GET /moods/{id}/tracks | Published tracks in the mood, newest first. Unknown mood returns 404. |
| GET /playlists/featured | Public playlists in editorial position order with at least one playable track. Includes track_count and the first available cover in track order. |

Personal and popular rankings use all-time qualified plays unless a time window is specified. Global popularity requires at least one play. The feed excludes removed, private and unready songs. Likes are resolved for the requesting listener.

### Timed lyrics

Apply Goose migration `0002_lyric_timing.sql` before starting the updated API. Uploads retain their source in `track_lyrics.lyrics` and store parsed text and timing in `playback`. Existing rows without playback data still use the legacy reader. The owner GET returns `lyrics` and `format` (null for older rows).

Send up to 128 KiB of UTF-8 and 1,000 timed lines. Supported formats are `txt` (literal text), `lrc` (one increasing timestamp per line), `srt`, `vtt` (WEBVTT header), and `ttml` (song-relative paragraph or span times using clock times or ms, s, m, h offsets). TTML frame and tick timing and relative time containers are unsupported. Start times must increase. For overlapping cues the most recently started line takes priority.

Listeners receive plain `lyrics` and ordered `lines` such as `{"start_ms":2500,"end_ms":4100,"text":"First line"}`. Plain text returns an empty array. End times are optional. Without one the line remains active until the next start. Timed TTML spans also provide a `words` array with text and millisecond timing.

### Loading Home

The response has a `sections` array and `next_offset`. Each section contains `key`, `title`, `type` and `items`. Each preview contains up to eight items. The default response includes all ten sections. Use `next_offset` as the next request's `offset` and stop at null. Empty sections keep their position and return `items: []` so the app can hide them without changing pagination.

| Section key | Full list |
|---|---|
| recently_played | /me/recently-played |
| new_releases | /tracks/new-releases |
| top_artists | /me/top-artists |
| top_tracks | /me/top-tracks |
| trending | /tracks/trending |
| featured_playlists | /playlists/featured |
| popular_artists | /artists/popular |
| popular_albums | /albums/popular |
| moods | /moods |
| genres | /genres |

### Reporting a listener market

The client can supply an optional two-letter country code on `POST /plays`. For example, send `{"track_id":42,"seconds_listened":35,"country_code":"KH"}`. The server uppercases the value and records it on qualified plays. This is a client-reported market, independent of the track's country of origin. The server does not infer location. Older plays and plays without a market count only toward global and personal statistics. Nonempty chart rankings can take up to 60 seconds to refresh. An empty regional chart stays empty until it has matching plays.

Run the Home test against a fresh, disposable database migrated through 0005 and a local Redis instance.

```sh
HOME_TEST_DATABASE_URL="$TEST_DATABASE_URL" TEST_REDIS_URL=redis://127.0.0.1:6379/15 go test -count=1 -run TestHomeFeed ./internal/catalog
```

## Catalog search on a single EC2 host

Authenticated `GET /search?q=...&limit=20&offset=0` returns tracks, artists and albums.
Use 2–100 Unicode code points after trimming. Both engines apply the same limit
(1–50, default 20) and offset per category, within the first 1,000 matches.
Invalid inputs return 400. Albums require a published track. A removed track
can shorten a page while the index catches up.
The API uses Meilisearch for ranking and MySQL for publication checks and
viewer-specific track cards. Until initial indexing succeeds or if search
requests fail, the API uses its existing MySQL substring search.

- Compose runs Meilisearch privately at `http://meilisearch:7700` with one CPU,
  2 GiB RAM and the persistent `meilidata` volume. No inbound port is needed.
- Set `MEILI_MASTER_KEY` in the host's private `.env.production` using
  `openssl rand -hex 32`. Keep the same value across restarts. The release
  script generates one when absent or blank. The API defaults to that key unless
  `MEILI_API_KEY` is provided with access to search, read/write/delete documents,
  create indexes and read tasks on tracks, artists and albums.
- For the first deployment back up the existing Compose and environment files,
  install the updated Compose file and deploy script together, then deploy the
  matching API release. Check `docker compose --env-file .env.production logs
  --tail=50 api meilisearch` for `Meilisearch indexes ready` and check API health.
- Apply `mysql/0005_search_changes.sql` with a schema administrator before
  starting the new API. The Docker migration service includes this file.
  MySQL triggers queue changes to tracks, artist credits, artists and albums
  in the same transaction as each edit, including imports and scheduled releases.
  Each affected document has at most one pending row. With Meilisearch disabled,
  pending rows remain available for a future bootstrap.
- Run one indexing API process per deployment. It polls every two seconds,
  processes up to 500 changes at once, and acknowledges only the revisions
  confirmed by completed Meilisearch tasks. Failures back off from one second
  to one minute. A full in-memory comparison runs on startup, after a missing
  index is detected, and every six hours. Allow memory for the largest category.
- `GET /health` checks process liveness. `GET /ready` checks MySQL and Redis
  with a two-second deadline. Meilisearch is optional because MySQL can search.
  `GET /admin/health` requires an authenticated admin and includes Redis memory
  and error counters, ranking hits and misses, indexing backlog, last poll,
  failures and search counts. API counters reset on restart.

### Search integration checks

Use an empty, migrated MySQL test database and a dedicated disposable
Meilisearch instance. This test replaces documents in all three indexes.
Never set these variables to live services. Set TEST_MEILI_KEY if required.

```sh
SEARCH_TEST_DATABASE_URL="$TEST_DATABASE_URL" TEST_MEILI_URL=http://127.0.0.1:7700 go test -count=1 ./internal/search
```
