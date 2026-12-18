# Music uploads and playback

Run the Go services from the backend directory in three terminals.

```sh
make run-api
make run-worker
make run-media
```

The development media server is a separate process bound to loopback. For this workspace the local database and S3-compatible store use the Docker containers `musicapp-dev-db` and `musicapp-dev-storage`. Restart them with `docker start musicapp-dev-db musicapp-dev-storage` if stopped. On a new database run `make migrate` and `make migrate-river` first. FFmpeg and ffprobe must be on the worker's PATH. The existing authentication configuration still needs a working email provider or Google login.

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

Limits per creator are two pending tickets, ten tickets per rolling 24 hours and 1 GiB of original files including reservations. Each ticket expires in 15 minutes. Files must be at most 200 MiB and 15 minutes long. MP3, WAV, FLAC, M4A, AAC and Ogg are supported. The worker checks for audio before generating 64, 128 and 256 kbps AAC HLS. Delete failed tracks to release space. Cleanup runs every 15 minutes after a one-hour grace period past both ticket expiry and removal. Existing records from before migration 7 retain their public catalog behavior and have no assigned creator.

## Deployment

- Keep both R2 buckets private. Disable direct public bucket URLs and any route that bypasses the Worker. The Go worker needs read, write, list and delete access for cleanup. The API requires access to sign PUT requests and inspect objects.
- For local development set MEDIA_CDN_URL to http://127.0.0.1:9081 and MEDIA_SIGNING_SECRET to a random secret of at least 32 ASCII characters. Loopback URLs are for clients on the same machine.
- For production copy edge/wrangler.toml.example to edge/wrangler.toml and set the MEDIA binding to the processed bucket. In edge, set the Worker secret with `wrangler secret put MEDIA_SIGNING_SECRET` and deploy with `wrangler deploy`. Use a new production secret, shared only with the API. Set MEDIA_CDN_URL to the HTTPS Worker origin without a path and restart the API. Set neither variable to disable streaming (503).
- The Worker checks the signed path on every manifest and segment. Preserve relative paths when generating HLS. Do not cache a response before verifying the signature. No audio goes through the Go API.
- Apply the migration and upgrade the API and worker together. Do not run the old API against a catalog containing private tracks because its search ignores visibility.

## Verification

`go test ./...`, `go vet ./...` and `node --test edge/worker.test.mjs` run local checks. The full upload test additionally requires a **disposable** migrated PostgreSQL database, Node 24, FFmpeg and a disposable S3-compatible endpoint with credentials localtest/localtestonly. It runs River jobs and cleanup on the supplied test database.

```sh
MEDIA_TEST_DATABASE_URL="$TEST_DATABASE_URL" MEDIA_TEST_ENDPOINT=http://127.0.0.1:59089 go test -count=1 -v ./internal/media
```

The test uploads synthetic audio, checks cross-account access and duplicate requests, runs the real worker, and decodes HLS through the edge handler with a local R2 binding substitute.

## Redis and listener activity

Start local Redis with `docker start musicapp-dev-redis` if stopped. The API checks Redis at startup and defaults to `redis://127.0.0.1:6379/0`. For a fresh development setup use the following command and run `make migrate` through migration 8.

```sh
docker run -d --name musicapp-dev-redis -p 127.0.0.1:6379:6379 redis:7-alpine redis-server --save '' --appendonly no --maxmemory 128mb --maxmemory-policy noeviction
```

Compose provides a private Redis service for the API. Keep it isolated because session values contain account data. Use a dedicated database and a TLS Redis URL for remote connections. Behind a reverse proxy set TRUSTED_PROXY_CIDR to its exact source network only if the proxy overwrites X-Real-IP. Otherwise the API uses the peer address and clients behind one proxy share its limits.

All five routes below require a session.

| Route | Behavior |
|---|---|
| POST /plays | Send `{"track_id":1,"seconds_listened":30}` once the listener reaches 30 seconds or half the duration, whichever comes first. Only published tracks qualify. A short play returns 422. A duplicate returns 200 with `{"counted":false}`. |
| POST /reports | Send `{"track_id":1,"reason":"Incorrect attribution"}`. Returns 201 once per user and published track, then 409. |
| GET /tracks/top | Up to 50 published tracks ordered by all-time plays |
| GET /tracks/trending | Up to 50 published tracks ordered by plays in the last 24 hours |
| GET /artists/{id} | Artist profile with up to 50 most recently published tracks |

Redis suppresses repeat plays for five minutes per listener and track. A PostgreSQL transaction serializes cache misses for that pair so a Redis restart cannot double-count them. The listening duration is reported by the client. It is not independent proof of playback.

Sessions are cached by token hash for at most 60 seconds and never past their database expiry. Logout and password reset invalidate affected sessions. Charts and artist pages are cached for 60 seconds. Publish, unpublish and removal retire the current catalog cache. Playback authorization always checks the database.

| Redis rate limit | Default |
|---|---|
| Signup start / finish per IP | 10 / 15 per hour |
| Google authentication per IP | 60 per hour |
| Code requests per IP | 30 per hour across purposes |
| Code requests per normalized address | 5 per hour per purpose, plus the existing database limit of 5 codes per hour overall |
| Code verification and reset submissions per IP | 60 per 15 minutes |
| Upload ticket requests per account | 10 per minute in addition to upload quotas |
| Report attempts per account | 5 per hour |

Attempts include invalid requests. Fixed windows start on the first request. Rate-limited requests return 429 with Retry-After in seconds. Redis restarts clear counters. While Redis is unavailable after startup, session reads, catalog reads and play counting fall back to PostgreSQL. Rate-limited actions and logout return 503 until Redis recovers. Monitor Redis memory and availability.

To run the Redis integration tests use an isolated Redis database and migrated disposable PostgreSQL database.

```sh
TEST_REDIS_URL=redis://127.0.0.1:6379/15 ACTIVITY_TEST_DATABASE_URL="$TEST_DATABASE_URL" SIGNUP_TEST_DATABASE_URL="$TEST_DATABASE_URL" go test -count=1 ./internal/analytics ./internal/auth
```

## Playlists and liked songs

Apply migration 9 before starting the API. All routes require a bearer session. Playlists default to private. Other signed-in users can view a public playlist by ID. Only the owner can change it. Inaccessible playlists return 404.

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

Run `LIBRARY_TEST_DATABASE_URL="$TEST_DATABASE_URL" go test -count=1 ./internal/playlists` with a disposable migrated PostgreSQL database.

## Social and discovery

Apply migration 10. These routes require a bearer session. All four list endpoints return JSON arrays and accept `limit` (1–100, default 20) and `offset` (nonnegative, default 0).

| Route | Behavior |
|---|---|
| POST /artists/{id}/follow | Follow an artist. Returns 204 or 404 for an unknown artist. |
| DELETE /artists/{id}/follow | Unfollow an artist. Returns 204. |
| GET /me/following | Followed artists ordered by followed_at, newest first. |
| GET /me/recently-played | One entry per track, ordered by the listener's latest play. |
| GET /me/history | Every counted play by the signed-in listener, newest first. |
| GET /tracks/new-releases | Singles and album tracks ordered by published_at, newest first. |

Follow and unfollow accept no body and are safe to retry. Track lists include only published, ready, nonremoved songs. Listening entries include the track summary, play_id, played_at and seconds_listened. They use the qualified plays stored by POST /plays. New releases include published_at.

Run `DISCOVERY_TEST_DATABASE_URL="$TEST_DATABASE_URL" go test -count=1 ./internal/social` against a disposable migrated PostgreSQL database.

## Creator management

These routes require a bearer session and use the current creator's profile. No additional migration is needed after migration 10. A missing or inaccessible resource returns 404.

| Method and route | Request and result |
|---|---|
| PATCH /me/artist | Send any of `{"name":"Jay","username":"jaymusic","bio":"Singer"}`. Returns the profile. A duplicate username returns 409. |
| PUT /me/artist/image | Send raw JPEG or PNG bytes. Returns image_url. |
| PATCH /tracks/{id} | Send any of `{"title":"Night","description":"Live","album_id":3,"track_number":1}`. The album must belong to you. Set album_id to null to detach the track and clear its number. |
| PATCH /albums/{id} | Send title or release_date in YYYY-MM-DD format, or both. A null release_date clears it. |
| PUT /albums/{id}/cover | Send raw JPEG or PNG bytes. Returns cover_url. |
| DELETE /albums/{id} | Returns 204. Tracks remain available as singles and retain their publication state, likes and plays. |
| GET /me/analytics?days=30 | Returns aggregate and per-track plays, unique listeners and listening seconds for the last 1–365 days, default 30. Likes and followers are current totals. Removed tracks are excluded. |

Use the image bytes as the PUT body, without multipart encoding. Artwork is public to anyone with its URL. The API accepts up to 5 MiB, 4096 pixels per side and 8 megapixels, then re-encodes as JPEG and stores it in the processed bucket. The limit is 20 artwork attempts per account per hour. Replacement and album deletion trigger best-effort cleanup of previous managed objects. Edge caches can retain images for up to an hour. Deploy the updated Worker for production artwork delivery. Audio remains on the signed HLS path.

Run the creator integration test with CREATOR_TEST_DATABASE_URL and MEDIA_TEST_ENDPOINT set to disposable services as described in Verification.
