#!/bin/bash
# Цикл установщика. Работает в контейнере updater (без сети), раз в 30 с запускает docker/update.sh.
# Папка проекта смонтирована в /project; compose должен видеть её под настоящим путём на сервере
# (тома ./data Docker понимает только так) — делаем ссылку «настоящий путь → /project».
set -u
trap 'exit 0' TERM INT
ME="${HOSTNAME:-$(hostname)}"
HOST="$(docker inspect --format '{{range .Mounts}}{{if eq .Destination "/project"}}{{.Source}}{{end}}{{end}}' "$ME" 2>/dev/null)"
P="$(docker inspect --format '{{index .Config.Labels "com.docker.compose.project"}}' "$ME" 2>/dev/null)"
if [ -z "$HOST" ] || [ -z "$P" ]; then
  echo "updater: нет доступа к Docker (docker.sock) или не удалось узнать проект — жду"
  mkdir -p /project/data/updates
  echo "$(date '+%Y-%m-%dT%H:%M:%S') container-nodocker" > /project/data/updates/heartbeat
  while true; do sleep 3600 & wait $!; done
fi
if [ "$HOST" != "/project" ]; then
  mkdir -p "$(dirname "$HOST")"
  [ -L "$HOST" ] || [ -e "$HOST" ] || ln -s /project "$HOST"
fi
echo "updater: проект $P, папка $HOST"
P="$P" bash "$HOST/docker/tidy.sh"
export UPDATER_DIR="$HOST" UPDATER_PROJECT="$P" IN_CONTAINER=1
while true; do
  bash "$HOST/docker/update.sh"
  sleep 30 & wait $!
done
