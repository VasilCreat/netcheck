#!/bin/sh
# NetCheck VLESS standalone installation; run as root in DSM Task Scheduler.
set -eu
umask 077
export PATH=/usr/local/bin:/usr/bin:/bin:/usr/syno/bin:/usr/syno/sbin:/var/packages/ContainerManager/target/usr/bin:$PATH
cd "$(dirname "$0")"
DIR=$(pwd -P)
NAME=netcheck-vless
IMAGE=netcheck-vless:latest
BIND=${GW_BIND:-192.168.11.152}
DATA="$DIR/data"
[ "$(id -u)" = 0 ] || { echo "Run this script as root."; exit 1; }
[ "$(uname -m)" = x86_64 ] || { echo "This image requires x86_64 (AMD64)."; exit 1; }
command -v docker >/dev/null || { echo "Docker not found."; exit 1; }
docker info >/dev/null
if docker container inspect "$NAME" >/dev/null 2>&1; then
  echo "Container $NAME already exists; no changes made."
  docker ps -a --filter "name=^/$NAME$"
  exit 1
fi
echo "Checking package..."
sha256sum -c SHA256SUMS
echo "Importing local image..."
docker load -i netcheck-vless.tar
[ "$(docker image inspect --format '{{.Os}}/{{.Architecture}}' "$IMAGE")" = linux/amd64 ]
mkdir -p "$DATA"
[ ! -L "$DATA" ] || { echo "Data directory must not be a symbolic link."; exit 1; }
chown 0:0 "$DATA"
chmod 700 "$DATA"
echo "Starting $NAME..."
docker run -d --pull=never --name "$NAME" --network host --restart unless-stopped \
  --cap-drop ALL --security-opt no-new-privileges:true --read-only --tmpfs /tmp \
  --log-driver json-file --log-opt max-size=2m --log-opt max-file=2 \
  -e GW_DATA=/data -e "GW_PANEL=$BIND:18090" -e "GW_LISTEN=$BIND" \
  --mount "type=bind,src=$DATA,dst=/data" "$IMAGE"
i=0
while [ "$i" -lt 20 ]; do
  if curl --noproxy '*' -fsS --max-time 2 "http://$BIND:18090/api/health"; then
    echo
    echo "Ready: http://$BIND:18090"
    exit 0
  fi
  i=$((i+1))
  sleep 1
done
echo "Panel did not respond. Check container status and logs in DSM."
docker ps -a --filter "name=^/$NAME$"
exit 1
