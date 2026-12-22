import os, sys, json, subprocess, re, fcntl
from pathlib import Path
os.chdir(Path(__file__).resolve().parent)
lock=open('lock','a')
fcntl.flock(lock,fcntl.LOCK_EX|fcntl.LOCK_NB)
def sql(s):
 return subprocess.check_output(['docker','exec','-i','musicapp-mysql','sh','-c','MYSQL_PWD="$MYSQL_PASSWORD" mysql -NBr --default-character-set=utf8mb4 -u"$MYSQL_USER" "$MYSQL_DATABASE"'],input=s,text=True).strip()
def save(state):
 Path('pending.tmp').write_text(json.dumps(state))
 Path('pending.tmp').replace('pending.json')
def cron(enable):
 line=f"* * * * * /usr/bin/python3 {Path.cwd()}/release.py >> {Path.cwd()}/release.log 2>&1"
 old=subprocess.run(['crontab','-l'],capture_output=True,text=True)
 if old.returncode and 'no crontab' not in old.stderr:raise RuntimeError(old.stderr)
 lines=[x for x in old.stdout.splitlines() if x!=line]
 if enable:lines.append(line)
 subprocess.run(['crontab','-'],input=''.join(x+'\n' for x in lines),text=True,check=True)
rows=json.loads(Path('import-report.json').read_text())
assert len(rows)==len({x['id'] for x in rows})==198
for x in rows:
 assert re.fullmatch(r'originals/6/khmer/[a-f0-9]{64}/audio.mp3',x['key'])
values=','.join("(%d,%d,'%s',%d)"%(r['id'],r['artist_id'],r['key'],r['cues']) for r in rows)
base=f"""CREATE TEMPORARY TABLE targets(id BIGINT PRIMARY KEY,artist BIGINT,k VARBINARY(200),cues INT);
INSERT INTO targets VALUES {values};
CREATE TEMPORARY TABLE check_count(n int CHECK(n=198));
START TRANSACTION;
INSERT INTO check_count SELECT count(*) FROM tracks t JOIN targets x ON t.id=x.id AND t.original_key=x.k
JOIN track_artists ta ON ta.track_id=t.id AND ta.artist_id=x.artist AND ta.role='main'
JOIN albums al ON al.id=t.album_id AND al.artist_id=x.artist
LEFT JOIN track_lyrics l ON l.track_id=t.id WHERE t.owner_id=6 AND t.removed_at IS NULL
AND (x.cues=0 OR (l.playback->>'$.format'='lrc' AND JSON_LENGTH(l.playback,'$.lines')=x.cues));
"""
if '--init' in sys.argv:
 assert not Path('pending.json').exists()
 stamp=sql(base+"""SET @confirmed=now(6);
 UPDATE tracks t JOIN targets x ON x.id=t.id AND x.k=t.original_key
 SET t.rights_confirmed_at=@confirmed WHERE t.owner_id=6 AND t.removed_at IS NULL AND t.visibility='private'
 AND t.rights_confirmed_at IS NULL AND t.scheduled_at IS NULL AND t.published_at IS NULL;
 INSERT INTO check_count VALUES (ROW_COUNT());
 SELECT @confirmed; COMMIT;""")
 save(dict(stamp=stamp,ids=[r['id'] for r in rows]))
 cron(True)
state=json.loads(Path('pending.json').read_text())
assert re.fullmatch('[0-9: .-]+',state['stamp'])
if not state['ids']:
 cron(False);sys.exit()
ids=','.join(str(int(i)) for i in state['ids'])
result=sql(base.split("CREATE TEMPORARY TABLE check_count")[0]+f"""
START TRANSACTION;
SET @due=now(6);
UPDATE tracks t JOIN targets x ON x.id=t.id AND x.k=t.original_key
 SET t.scheduled_at=@due WHERE EXISTS (SELECT 1 FROM track_artists a WHERE a.track_id=t.id AND a.artist_id=x.artist AND a.role='main') AND t.id IN ({ids}) AND t.status='ready' AND t.owner_id=6
 AND t.removed_at IS NULL AND t.rights_confirmed_at='{state['stamp']}' AND t.visibility='private'
 AND t.published_at IS NULL AND t.scheduled_at IS NULL;
UPDATE albums a JOIN tracks t ON a.id=t.album_id JOIN targets x ON t.id=x.id AND x.artist=a.artist_id
 SET a.scheduled_at=@due WHERE t.scheduled_at=@due AND a.scheduled_at IS NULL AND a.published_at IS NULL
 AND NOT EXISTS (SELECT 1 FROM tracks other WHERE other.album_id=a.id AND other.original_key NOT LIKE 'originals/6/khmer/%');
SELECT t.id,t.status,t.visibility,t.scheduled_at IS NOT NULL FROM tracks t JOIN targets x ON t.id=x.id AND t.original_key=x.k WHERE t.removed_at IS NULL AND t.owner_id=6 AND t.rights_confirmed_at='{state['stamp']}';
COMMIT;""")
pending=[];public=scheduled=0
for line in result.splitlines():
 i,status,vis,sched=line.split()
 if vis=='public':public+=1
 elif int(sched):scheduled+=1
 elif int(i) in state['ids']:pending.append(int(i))
assert len(result.splitlines())<=198
print('public',public,'scheduled',scheduled,'pending',len(pending))
state['ids']=pending
save(state)
if not pending:cron(False)
