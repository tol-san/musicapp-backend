#!/usr/bin/env bash
# Exercise the release commands without contacting Docker Hub, SSH or production.
set -euo pipefail
cd "$(dirname "$0")/.."
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
cp deploy/deploy.sh "$tmp/"
export PATH="$tmp:$PATH" LOG="$tmp/log"
cat > "$tmp/docker" <<'MOCK'
#!/usr/bin/env bash
echo "$*" >> "$LOG"
case "$*" in
  *" pull "*) [[ $FAIL != pull ]] ;;
  *"pg_dump"*) echo archive ;;
  *"pg_restore"*) read -r archive && [[ $archive == archive && $FAIL != backup ]] ;;
  *" up "*) [[ $FAIL != migrate ]] ;;
  inspect*) echo "running mrtol/${!#}:1.0.2" ;;
esac
MOCK
echo '#!/bin/bash
[[ $FAIL != health ]] && echo ok' > "$tmp/curl"
echo '#!/bin/bash
echo "$*" >> "$LOG"
if [[ "$*" == *"cmp -s compose.yaml"* ]]; then
  cmp -s "${REMOTE_COMPOSE:-deploy/compose.yaml}" -
fi' > "$tmp/ssh"
echo '#!/bin/bash
exit 0' > "$tmp/sleep"
cp "$tmp/sleep" "$tmp/go"
chmod +x "$tmp"/{docker,curl,ssh,sleep,go}
if make deploy VERSION=latest >/dev/null 2>&1; then exit 1; fi
echo stale > "$tmp/stale.yaml"
if REMOTE_COMPOSE="$tmp/stale.yaml" make deploy VERSION=1.0.2 >/dev/null 2>&1; then exit 1; fi
if grep -q '/opt/musicapp/deploy.sh' "$LOG"; then exit 1; fi
make release VERSION=1.0.2 >/dev/null
grep -qx 'push mrtol/musicapp-api:1.0.2' "$LOG"
grep -qx 'push mrtol/musicapp-worker:1.0.2' "$LOG"
grep -qx 'musicapp /opt/musicapp/deploy.sh 1.0.2' "$LOG"
echo 'APP_VERSION=1.0.1' > "$tmp/.env.production"
echo 'SMTP_FROM=noreply@yourdomain.com' >> "$tmp/.env.production"
: > "$LOG"
if FAIL= "$tmp/deploy.sh" 1.0.2 > "$tmp/result" 2>&1; then exit 1; fi
grep -q 'Replace SMTP_FROM' "$tmp/result"
if grep -q ' pull ' "$LOG"; then exit 1; fi
sed -i 's/@yourdomain.com/@music.example/' "$tmp/.env.production"
for failure in pull backup migrate health; do
  : > "$LOG"
  if FAIL=$failure "$tmp/deploy.sh" 1.0.2 >/dev/null 2>&1; then exit 1; fi
  grep -qx 'APP_VERSION=1.0.1' "$tmp/.env.production"
  if [[ $failure == pull || $failure == backup ]]; then
    if grep -q ' up ' "$LOG"; then exit 1; fi
  fi
done
FAIL= "$tmp/deploy.sh" 1.0.2
grep -qx 'APP_VERSION=1.0.2' "$tmp/.env.production"
echo 'Deployment simulations passed'
