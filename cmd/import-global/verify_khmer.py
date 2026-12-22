"""Read-only check of this import against its local manifest."""
import collections
import json
import pathlib
import re
import subprocess

base = pathlib.Path(__file__).resolve().parents[3] / "khmer-catalog" / "prepared"
rows = json.loads((base / "manifest.json").read_text())
artists = {x["apple_artist_id"]:x["artist_id"] for x in json.loads((base.parent / "artist-mapping.json").read_text())}
sql = """
SELECT JSON_OBJECT('id',t.id,'artist_id',a.id,'artist',a.name,'title',t.title,
'visibility',t.visibility,'genre',g.name,'release_date',date_format(t.release_date,'%Y-%m-%d'),'cover_url',t.cover_url,'track_number',t.track_number,'album',al.title,'status',t.status,'key',convert(t.original_key using utf8mb4),
'bytes',u.size_bytes,'lines',json_extract(l.playback,'$.lines[*].start_ms'),
'queued',j.track_id is not null)
FROM tracks t JOIN track_artists ta ON ta.track_id=t.id AND ta.role='main'
JOIN artists a ON a.id=ta.artist_id JOIN albums al ON al.id=t.album_id AND al.artist_id=a.id
JOIN uploads u ON u.track_id=t.id AND u.object_key=t.original_key AND u.user_id=6
JOIN track_genres tg ON tg.track_id=t.id JOIN genres g ON g.id=tg.genre_id
LEFT JOIN track_lyrics l ON l.track_id=t.id AND l.playback->>'$.format'='lrc'
LEFT JOIN transcode_jobs j ON j.track_id=t.id
WHERE t.original_key LIKE 'originals/6/khmer/%' AND t.owner_id=6
AND t.removed_at IS NULL
"""
cmd = """docker exec -i musicapp-mysql sh -c 'MYSQL_PWD="$MYSQL_PASSWORD" mysql -NBr --default-character-set=utf8mb4 -u"$MYSQL_USER" "$MYSQL_DATABASE"'"""
data = subprocess.check_output(["ssh", "-o", "BatchMode=yes", "musicapp-aws", cmd], input=sql, text=True)
live = [json.loads(line) for line in data.splitlines()]
index = {r["key"]: r for r in live}
assert len(index) == len(live)
report = []
for r in rows:
    key = "originals/6/khmer/" + r["sha256"] + "/audio.mp3"
    t = index[key]
    r["artist_id"]=artists[r["apple_artist_id"]]
    for field in ("artist", "artist_id", "album", "title", "genre", "track_number", "cover_url", "release_date"):
        assert t[field] == r[field], (r["number"], field)
    assert t["bytes"] == r["size_bytes"]
    lrc = (base / r["directory"] / "lyrics.lrc").read_text() if r["lyrics_status"]!="unavailable" else ""
    times = {(int(m)*60+int(s))*1000+int((ms+'000')[:3]) for m,s,ms in
             re.findall(r'(?m)^\s*\[(\d+):(\d+)(?:\.(\d+))?\]', lrc)}
    assert sorted(times) == (t.pop("lines") or []), r["number"]
    report.append(dict(t, number=r["number"], cues=len(times),lyrics_status=r["lyrics_status"]))
print(len(report), "verified", collections.Counter(t["status"] for t in report),
      "queued",sum(int(t["queued"]) for t in report))
(base.parent / "import-report.json").write_text(json.dumps(report, ensure_ascii=False, indent=2))
