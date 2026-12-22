#!/usr/bin/env bash
# Installed alongside compose.yaml and .env.production in /opt/musicapp.
set -euo pipefail
umask 077
cd "$(dirname "$0")"
env_file=.env.production
unset APP_VERSION DOCKERHUB_USERNAME
compose() { docker compose --env-file "$env_file" -f compose.yaml "$@"; }
health() {
  local code
  curl -fsS --max-time 3 http://127.0.0.1:8080/health | grep -qx ok || return 1
  code=$(curl -sS --max-time 3 -o /dev/null -w '%{http_code}' http://127.0.0.1:8080/ready) || return 1
  # Older rollback images only expose /health.
  [[ $code == 200 || $code == 404 ]]
}

[[ $# == 1 || $# == 2 ]] || { echo "Usage: $0 status | x.y.z [Docker Hub username]" >&2; exit 2; }
if [[ $1 == status ]]; then
  compose ps -a
  health
  echo "API health OK"
  exit 0
fi
version=$1
registry_user=${2:-}
if [[ -n $registry_user && ! $registry_user =~ ^[a-z0-9][a-z0-9_-]*$ ]]; then
  echo "Invalid Docker Hub username" >&2
  exit 2
fi
[[ $version =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "Expected x.y.z" >&2; exit 2; }
exec 9>.deploy.lock
flock -n 9 || { echo "Another deployment is running" >&2; exit 1; }
[[ $(grep -c '^APP_VERSION=' "$env_file") == 1 ]] || { echo "Expected one APP_VERSION setting" >&2; exit 1; }
previous=$(sed -n 's/^APP_VERSION=//p' "$env_file")
[[ $previous == mysql-v1 || $previous =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "Invalid current APP_VERSION" >&2; exit 1; }
echo "Deploying $version (configured version $previous)"
mkdir -p backups
backup=$(mktemp -d "backups/$(date -u +%Y%m%dT%H%M%SZ)-$previous-XXXXXX")
candidate=$(mktemp .env.deploy.XXXXXX)
trap 'rm -f "$candidate"' EXIT
sed "s/^APP_VERSION=.*/APP_VERSION=$version/" "$env_file" > "$candidate"
# Bootstrap images were loaded over SSH. Only switch to the published
# namespace in the candidate so a failed first release keeps the local tags.
if [[ -n $registry_user ]]; then
  [[ $(grep -c '^DOCKERHUB_USERNAME=' "$candidate") == 1 ]] || exit 1
  sed -i "s/^DOCKERHUB_USERNAME=.*/DOCKERHUB_USERNAME=$registry_user/" "$candidate"
elif [[ $previous == mysql-v1 ]]; then
  echo "Specify the Docker Hub username for the first published release" >&2
  exit 2
fi
# Replace an empty template entry without rotating an existing key.
sed -i -E '/^MEILI_MASTER_KEY=[[:space:]]*$/d' "$candidate"
if ! grep -q '^MEILI_MASTER_KEY=' "$candidate"; then
  key=$(openssl rand -hex 32)
  printf '\nMEILI_MASTER_KEY=%s\n' "$key" >> "$candidate"
fi
env_file=$candidate
compose config --quiet
if grep -Eiq '^[[:space:]]*(export[[:space:]]+)?SMTP_FROM[[:space:]]*=.*@yourdomain[.]com([^[:alnum:].-]|$)' "$env_file"; then
  echo "Replace SMTP_FROM in .env.production with a sender on a verified domain before deploying." >&2
  exit 1
fi
compose pull api worker meilisearch

echo "Backing up MySQL to $backup"
cp .env.production "$backup/.env.production"
compose exec -T mysql sh -ec 'MYSQL_PWD="$MYSQL_PASSWORD" mysqldump --single-transaction --no-tablespaces --set-gtid-purged=OFF --hex-blob -u "$MYSQL_USER" "$MYSQL_DATABASE"' > "$backup/database.sql.partial"
tail -n 1 "$backup/database.sql.partial" | grep -q '^-- Dump completed'
mv "$backup/database.sql.partial" "$backup/database.sql"

# Compose runs Goose before starting either new service. Never downgrade the DB automatically.
failed() {
  echo "Deployment failed. Config still points to $previous. Containers or schema may have changed." >&2
  echo "Inspect docker compose --env-file .env.production logs --tail=80 migrate api worker" >&2
  echo "Backup: $backup" >&2
  if [[ $previous =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
    echo "To reapply compatible previous images, run ./deploy.sh $previous" >&2
  else
    echo "To reapply compatible local images, run docker compose --env-file .env.production up -d --pull never api worker" >&2
  fi
}
trap failed ERR
compose up -d api worker
ready() {
  local service
  for service in api worker; do
    [[ $(docker inspect --format '{{.State.Status}} {{.Config.Image}}' "musicapp-$service") == "running "*/musicapp-"$service":"$version" ]] || return 1
  done
  health
}
for attempt in {1..30}; do
  if ready && sleep 2 && ready; then
    mv -T "$candidate" .env.production
    trap - ERR
    echo "Deployed $version. API health OK, worker running."
    exit 0
  fi
  sleep 2
done
failed
exit 1
