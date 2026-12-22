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
  *"mysqldump"*) [[ $FAIL != backup ]] && echo "-- Dump completed" ;;
  *" up "*) [[ $FAIL != migrate ]] ;;
  inspect*) echo "running mrtol/${!#}:1.0.2" ;;
esac
MOCK
echo '#!/bin/bash
if [[ ${!#} == */ready ]]; then
  case $FAIL in
    readiness) echo 503 ;;
    legacy) echo 404 ;;
    *) echo 200 ;;
  esac
else
  [[ $FAIL != health ]] && echo ok
fi' > "$tmp/curl"
echo '#!/bin/bash
echo "$*" >> "$LOG"
if [[ "$*" == *"cmp -s compose.yaml"* ]]; then
  cmp -s "${REMOTE_COMPOSE:-deploy/compose.yaml}" -
fi' > "$tmp/ssh"
echo '#!/bin/bash
exit 0' > "$tmp/sleep"
cp "$tmp/sleep" "$tmp/go"
chmod +x "$tmp"/{docker,curl,ssh,sleep,go}
cat > "$tmp/aws" <<'MOCK'
#!/usr/bin/env bash
echo "$*" >> "$LOG"
MOCK
chmod +x "$tmp/aws"
for action in start stop; do
  : > "$LOG"
  make vm "$action" >/dev/null
  operation="$action-instances"
  [[ $(wc -l < "$LOG") == 1 ]]
  grep -q "^ec2 $operation --region ap-southeast-2 --instance-ids i-00485bcd28093a459" "$LOG"
done
: > "$LOG"
if make vm start stop >/dev/null 2>&1; then exit 1; fi
[[ ! -s $LOG ]]
make vm status >/dev/null
[[ $(wc -l < "$LOG") == 1 ]]
grep -q ' musicapp-aws /opt/musicapp/deploy.sh status$' "$LOG"
: > "$LOG"
make vm-status >/dev/null
grep -q ' musicapp-aws /opt/musicapp/deploy.sh status$' "$LOG"
: > "$LOG"
for target in "vm logs" "vm-logs"; do
  read -ra args <<< "$target"
  make "${args[@]}" >/dev/null
  [[ $(wc -l < "$LOG") == 1 ]]
  grep -Fq ' musicapp-aws cd /opt/musicapp && docker compose --env-file .env.production logs --tail=100 api worker meilisearch' "$LOG"
  : > "$LOG"
done
make -n logs | grep -Fq 'deploy/compose.yaml logs --tail=100 api worker migrate'
if make deploy VERSION=latest >/dev/null 2>&1; then exit 1; fi
echo stale > "$tmp/stale.yaml"
if REMOTE_COMPOSE="$tmp/stale.yaml" make deploy VERSION=1.0.2 >/dev/null 2>&1; then exit 1; fi
if grep -q '/opt/musicapp/deploy.sh' "$LOG"; then exit 1; fi
make release VERSION=1.0.2 >/dev/null
grep -qx 'push mrtol/musicapp-api:1.0.2' "$LOG"
grep -qx 'push mrtol/musicapp-worker:1.0.2' "$LOG"
grep -q ' musicapp-aws /opt/musicapp/deploy.sh 1.0.2 mrtol$' "$LOG"
: > "$LOG"
if make redeploy VERSION=latest >/dev/null 2>&1; then exit 1; fi
[[ ! -s $LOG ]]
if REMOTE_COMPOSE="$tmp/stale.yaml" make redeploy VERSION=2.2.0 >/dev/null 2>&1; then exit 1; fi
[[ $(wc -l < "$LOG") == 1 ]]
: > "$LOG"
make redeploy VERSION=2.2.0 >/dev/null
grep -qx 'push mrtol/musicapp-api:2.2.0' "$LOG"
grep -qx 'push mrtol/musicapp-worker:2.2.0' "$LOG"
grep -Fq 'chmod 750' "$LOG"
grep -q ' musicapp-aws /opt/musicapp/deploy.sh 2.2.0 mrtol$' "$LOG"
tail -1 "$LOG" | grep -q ' musicapp-aws /opt/musicapp/deploy.sh status$'
printf 'APP_VERSION=1.0.1\nDOCKERHUB_USERNAME=mrtol\n' > "$tmp/.env.production"
echo 'MEILI_MASTER_KEY=' >> "$tmp/.env.production"
echo 'SMTP_FROM=noreply@yourdomain.com' >> "$tmp/.env.production"
: > "$LOG"
if FAIL= "$tmp/deploy.sh" 1.0.2 > "$tmp/result" 2>&1; then exit 1; fi
grep -q 'Replace SMTP_FROM' "$tmp/result"
if grep -q ' pull ' "$LOG"; then exit 1; fi
sed -i 's/@yourdomain.com/@music.example/' "$tmp/.env.production"
for failure in pull backup migrate health readiness; do
  : > "$LOG"
  if FAIL=$failure "$tmp/deploy.sh" 1.0.2 >/dev/null 2>&1; then exit 1; fi
  grep -qx 'APP_VERSION=1.0.1' "$tmp/.env.production"
  if [[ $failure == pull || $failure == backup ]]; then
    if grep -q ' up ' "$LOG"; then exit 1; fi
  fi
done
FAIL= "$tmp/deploy.sh" 1.0.2
grep -Eq "^MEILI_MASTER_KEY=[0-9a-f]{64}$" "$tmp/.env.production"
[[ $(grep -c '^MEILI_MASTER_KEY=' "$tmp/.env.production") == 1 ]]
FAIL=legacy "$tmp/deploy.sh" status >/dev/null
first_key=$(grep '^MEILI_MASTER_KEY=' "$tmp/.env.production")
FAIL= "$tmp/deploy.sh" 1.0.2 >/dev/null
[[ $(grep '^MEILI_MASTER_KEY=' "$tmp/.env.production") == "$first_key" ]]
grep -q "pull api worker meilisearch" "$LOG"
grep -qx 'APP_VERSION=1.0.2' "$tmp/.env.production"
printf 'APP_VERSION=mysql-v1\nDOCKERHUB_USERNAME=musicapp-local\n' > "$tmp/.env.production"
if FAIL=pull "$tmp/deploy.sh" 1.0.2 mrtol >/dev/null 2>&1; then exit 1; fi
grep -qx 'DOCKERHUB_USERNAME=musicapp-local' "$tmp/.env.production"
grep -qx 'APP_VERSION=mysql-v1' "$tmp/.env.production"
FAIL= "$tmp/deploy.sh" 1.0.2 mrtol >/dev/null
grep -qx 'DOCKERHUB_USERNAME=mrtol' "$tmp/.env.production"
grep -qx 'APP_VERSION=1.0.2' "$tmp/.env.production"
echo 'Deployment simulations passed'
