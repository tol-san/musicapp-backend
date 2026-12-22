# Global catalog import

This one-off importer targets the 104 validated entries in global-catalog/prepared/manifest.json. It checks Jay's existing owner ID 6, artist identity, and the private originals bucket before writing. The artist profiles stay unowned. Nothing here publishes tracks or records a rights confirmation.

Build from the backend root with `CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o /tmp/import-global ./cmd/import-global`. Run the binary with `-local` from the prepared folder for offline checks on Linux amd64.

On the AWS Docker host, place the binary, run.py and prepared files in a private staging directory with manifest.json at its root. From that directory, `python3 run.py` checks for existing tracks using the deployed database. The wrapper loads settings from musicapp-api in memory. Never paste credentials in this directory. Only run `python3 run.py -apply` for an authorized private import after reviewing the counts. Delete only the staging copies after verification.

The import reuses identical objects under originals/6/global/<audio SHA-256>/, verifies all four files by reading them back and stops on mismatch. The subsequent MySQL transaction registers the album, track, upload, main artist, lyric playback and HLS job. A failed transaction may leave verified R2 files available for retry. Duplicates are matched by deterministic key, existing importer hash or artist and trimmed case-insensitive title. This does not fingerprint re-encoded audio under a different title.

Run `python3 cmd/import-global/verify.py` locally from the backend checkout to compare this batch with the live database over SSH and refresh global-catalog/import-report.json. This is specific to the original 104-track batch. HLS processing is asynchronous. The report includes processing state at the time of verification.

## Khmer batch

Use the same Linux binary with -khmer and the separate khmer-catalog/prepared working directory. Keep artist-mapping.json in its parent. The 198-row batch resolves Apple artist IDs to live IDs by name and username. It registers available synchronized lyrics or uploader captions and leaves absent lyrics unset. Draft transcriptions are not imported. Audio, track metadata, and available plain and timed text are verified by reading the originals back from R2.

Run python3 cmd/import-global/verify_khmer.py from the backend checkout to refresh khmer-catalog/import-report.json. The separate AWS cron job in ~/.local/share/release-khmer-198/ schedules ready private tracks from the verified report only. It checks once per minute until the entire batch has been scheduled. Check release.log and pending.json on the server for progress. Rights confirmation is recorded at initialization only. Do not initialize again.
