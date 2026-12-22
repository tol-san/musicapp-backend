#!/usr/bin/env bash
# Run from the workstation. No action creates EC2 resources or modifies DNS.
set -euo pipefail
umask 077
cd "$(dirname "$0")"
region=ap-southeast-2
id=i-00485bcd28093a459
ip=13.237.74.51
domain=n7.santol.me
action=${1:-check}
case "$action" in
  vm-status|vm-start|vm-stop)
    case "$action" in
      vm-status) aws ec2 describe-instances --region "$region" --instance-ids "$id" --query 'Reservations[].Instances[].[State.Name,PublicIpAddress]' --output table ;;
      vm-start) aws ec2 start-instances --region "$region" --instance-ids "$id" ;;
      vm-stop) aws ec2 stop-instances --region "$region" --instance-ids "$id" ;;
    esac
    exit ;;
  check|setup|https|status) ;;
  *) echo "Usage: $0 check|setup|https|status|vm-status|vm-start|vm-stop" >&2; exit 2 ;;
esac
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
echo '13.237.74.51 ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIIKK5Z6wIbkqETYOePg8wmL8tRraS3AdpCDAFsTvK0SY' > "$tmp/hosts"
target() {
  ssh -F /dev/null -o BatchMode=yes -o ConnectTimeout=30 -o ConnectionAttempts=3 -o ServerAliveInterval=15 -o IdentitiesOnly=yes \
    -o StrictHostKeyChecking=yes -o UserKnownHostsFile="$tmp/hosts" \
    -i "$HOME/.ssh/musicapp-vm-key.pem" "ubuntu@$ip" "$@"
}
actual=$(aws ec2 describe-addresses --region "$region" --public-ips "$ip" --query 'Addresses[0].InstanceId' --output text)
[[ $actual == "$id" ]] || { echo "Unexpected Elastic IP association: $actual" >&2; exit 1; }
target "test \"\$(cat /sys/devices/virtual/dmi/id/board_asset_tag)\" = '$id'"
case "$action" in
check)
  target 'grep PRETTY_NAME /etc/os-release; nproc; free -h; df -h /; docker --version; docker ps --format "{{.Names}} {{.Status}}"; ss -lnt'
  ;;
setup)
  target 'sudo -n bash -se' <<'REMOTE'
set -euo pipefail
export DEBIAN_FRONTEND=noninteractive
apt-get update
compose=docker-compose-v2
if ! apt-cache show "$compose" 2>/dev/null | grep '^Version:' >/dev/null; then compose=docker-compose; fi
apt-get install -y docker.io "$compose" curl
systemctl enable --now docker
docker compose version
usermod -aG docker ubuntu
install -d -m 700 -o ubuntu -g ubuntu /opt/musicapp
REMOTE
  target 'docker info >/dev/null && docker compose version'
  ;;
https)
  [[ $(dig +short A "$domain") == "$ip" && -z $(dig +short AAAA "$domain") ]] || { echo 'Check public A and AAAA records before requesting HTTPS.'; exit 1; }
  target 'cd /opt/musicapp && curl -fsS http://127.0.0.1:8080/health | grep -qx ok'
  target 'cd /opt/musicapp && cat > Caddyfile.next' < Caddyfile
  target 'cd /opt/musicapp && bash -se' <<'REMOTE'
set -euo pipefail
dc() { docker compose --env-file .env.production --profile proxy "$@"; }
dc config -q
dc pull caddy </dev/null
docker run --rm -v "$PWD/Caddyfile.next:/tmp/Caddyfile:ro" "$(dc config --images caddy)" caddy validate --config /tmp/Caddyfile --adapter caddyfile </dev/null
if [[ -f Caddyfile ]]; then cp Caddyfile Caddyfile.previous; fi
rollback() {
  dc stop caddy </dev/null || true
  if [[ -f Caddyfile.previous ]]; then cp Caddyfile.previous Caddyfile; fi
  if [[ -f Caddyfile.previous ]]; then dc up -d --no-deps --force-recreate caddy </dev/null; fi
}
mv Caddyfile.next Caddyfile
trap rollback ERR
dc up -d --no-deps --force-recreate caddy </dev/null
healthy=0
for attempt in {1..45}; do
  if curl --max-time 4 --resolve n7.santol.me:443:127.0.0.1 -fs https://n7.santol.me/health | grep -qx ok; then healthy=1; break; fi
  sleep 2
done
[[ $healthy == 1 ]]
trap - ERR
dc ps
REMOTE
  curl -fsS --resolve "$domain:443:$ip" "https://$domain/health" | grep -qx ok
  target 'cd /opt/musicapp && docker compose --env-file .env.production up -d --no-deps worker && ./deploy.sh status'
  ;;
status) target 'cd /opt/musicapp && ./deploy.sh status' ;;
esac
