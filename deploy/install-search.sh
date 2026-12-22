#!/usr/bin/env bash
# Install the first Meilisearch configuration before deploying an already-pushed release.
set -euo pipefail
cd "$(dirname "$0")/.."
version=${1:?Usage: bash deploy/install-search.sh x.y.z}
[[ $version =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || exit 2
vm=${VM:-musicapp-aws}
ssh_host() { ssh -F "$HOME/.ssh/config" -o StrictHostKeyChecking=yes -o ConnectTimeout=10 "$vm" "$@"; }
bash -n deploy/deploy.sh
# Compare with the previously tracked deployment to protect host-only edits.
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
for file in compose.yaml deploy.sh; do
  git show "dd236d9:deploy/$file" > "$tmp/$file.old"
  cp "deploy/$file" "$tmp/$file"
done
tar -C "$tmp" -cf - compose.yaml deploy.sh compose.yaml.old deploy.sh.old | ssh_host 'set -eu
cd /opt/musicapp
umask 077
exec 9>.deploy.lock
flock -n 9 || { echo "Another deployment is running"; exit 1; }
mkdir -p backups
stage=$(mktemp -d backups/search-XXXXXXXX)
echo "Backup directory: $stage"
tar -xf - -C "$stage"
for file in compose.yaml deploy.sh; do
  if ! cmp -s "$file" "$stage/$file.old" && ! cmp -s "$file" "$stage/$file"; then
    echo "Unexpected remote changes in $file. Stopping before installation."
    diff -u "$stage/$file.old" "$file" || true
    exit 1
  fi
  cp -p "$file" "$stage/$file.before"
done
cp .env.production "$stage/env.before"
cp .env.production "$stage/env.next"
sed -i -E "/^MEILI_MASTER_KEY=[[:space:]]*$/d" "$stage/env.next"
if ! grep -q "^MEILI_MASTER_KEY=" "$stage/env.next"; then
  key=$(openssl rand -hex 32)
  printf "\nMEILI_MASTER_KEY=%s\n" "$key" >> "$stage/env.next"
fi
docker compose --env-file "$stage/env.next" -f "$stage/compose.yaml" config --quiet
docker compose --env-file "$stage/env.next" -f "$stage/compose.yaml" pull meilisearch
chmod 750 "$stage/deploy.sh"
mv "$stage/env.next" .env.production
mv "$stage/deploy.sh" deploy.sh
mv "$stage/compose.yaml" compose.yaml'
make deploy VM="$vm" VERSION="$version"
make vm-status VM="$vm"
ssh_host 'cd /opt/musicapp && docker compose --env-file .env.production logs --since=3m --tail=30 api meilisearch'
