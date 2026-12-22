#!/usr/bin/env bash
# One-off admin import. Uses the existing deployment SSH alias and Compose environment.
set -euo pipefail
cd "$(dirname "$0")"
folder="${MP3_DIR:-$HOME/Music/Khmer Hip Hop Mix/MP3}"
vm="${VM:-musicapp-aws}"
# Check the deployed database before building or transferring any audio.
creator_query() {
  ssh -T "$vm" 'docker exec -i musicapp-mysql sh -c '\''MYSQL_PWD="$MYSQL_PASSWORD" exec mysql -N -B -u "$MYSQL_USER" "$MYSQL_DATABASE"'\''' <<< "START TRANSACTION READ ONLY; $1; COMMIT;"
}
if [[ ${1:-} == --list-creators ]]; then
  creator_query "SELECT CONCAT('@',username) FROM artists WHERE owner_id IS NOT NULL AND username IS NOT NULL ORDER BY username"
  exit
fi
if [[ ${1:-} != --confirm-rights ]]; then
  echo "Run ./import-mp3.sh --confirm-rights [--public] [creator_username] only for music you may upload and share at the selected visibility." >&2
  exit 2
fi
shift
mode=private
publish=
if [[ ${1:-} == --public ]]; then
  mode=public
  publish=--public
  shift
fi
(( $# <= 1 )) || { echo "Unexpected arguments" >&2; exit 2; }
creator=${1:-}
if [[ -z $creator ]]; then read -rp 'Destination creator username (without @): ' creator; fi
[[ $creator =~ ^[a-z0-9_]{3,32}$ ]] || { echo "Invalid creator username" >&2; exit 2; }
# The username is restricted to ASCII letters, digits and underscores above.
found=$(creator_query "SELECT 1 FROM artists WHERE owner_id IS NOT NULL AND username='$creator'")
if [[ $found != 1 ]]; then
  echo "No creator @$creator on $vm. Run ./import-mp3.sh --list-creators or create a profile in Creator Studio. No files sent." >&2
  exit 1
fi
shopt -s nullglob
files=("$folder"/*.mp3)
(( ${#files[@]} )) || { echo "No MP3 files in $folder" >&2; exit 1; }
printf 'Importing %d MP3 files (%s) as @%s on %s\n' "${#files[@]}" "$mode" "$creator" "$vm"
arch=$(ssh "$vm" uname -m)
case "$arch" in
  x86_64) arch=amd64 ;;
  aarch64|arm64) arch=arm64 ;;
  *) echo "Unsupported host architecture: $arch" >&2; exit 1 ;;
esac
localdir=$(mktemp -d)
trap 'rm -f "$localdir/importer"; rmdir "$localdir"' EXIT
CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -trimpath -ldflags="-s -w" -o "$localdir/importer" ./cmd/import-mp3
remote=$(ssh "$vm" 'mktemp -d /tmp/music-import.XXXXXXXX')
[[ $remote =~ ^/tmp/music-import\.[a-zA-Z0-9]{8}$ ]] || exit 1
cleanup() {
  rm -f "$localdir/importer"; rmdir "$localdir"
  ssh "$vm" "rm -f '$remote/importer'; rmdir '$remote'" || echo "Check temporary directory $remote on $vm" >&2
}
trap cleanup EXIT
scp -q "$localdir/importer" "$vm:$remote/importer"
tar --format=posix -C "$folder" -cf - -- "${files[@]##*/}" |
  ssh -T "$vm" "cd /opt/musicapp && docker compose --env-file .env.production -f compose.yaml run --rm -T --no-deps -v '$remote/importer:/importer:ro' --entrypoint /importer api '$creator' --confirm-rights $publish"
