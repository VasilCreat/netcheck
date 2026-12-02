#!/bin/bash
# Уборка «хвостов» прерванного пересоздания контейнеров.
# Если docker compose пересоздаёт контейнер и его прервать, остаётся старый под именем «<12 знаков>_<проект>-<служба>-1»
# (в Container Manager такие видно), а новый — «создан», но не запущен. Правило:
#   хвост работает → он и остаётся: незапущенный «правильный» удаляем, хвосту возвращаем нормальное имя;
#   хвост не работает → удаляем его.
# Нужны: docker, переменная P (имя проекта).
set -u
P="${P:-${UPDATER_PROJECT:-}}"
[ -n "$P" ] || exit 0
ME="${HOSTNAME:-}"
docker ps -a --filter "label=com.docker.compose.project=$P" --format '{{.ID}} {{.Names}} {{.State}}' 2>/dev/null |
while read -r id name state; do
  case "$name" in
    [0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]_*) ;;
    *) continue ;;
  esac
  base="${name#*_}"
  pstate="$(docker inspect -f '{{.State.Status}}' "$base" 2>/dev/null)"
  if [ "$state" = "running" ]; then
    if [ "$pstate" = "running" ]; then
      echo "tidy: $name — лишний (работает и «$base»), удаляю"
      docker rm -f "$id" >/dev/null
    else
      [ -n "$pstate" ] && { echo "tidy: «$base» не запущен — удаляю его"; docker rm -f "$base" >/dev/null; }
      echo "tidy: $name → $base"
      docker rename "$id" "$base"
    fi
  else
    echo "tidy: $name не работает — удаляю"
    [ "${id:0:12}" = "${ME:0:12}" ] || docker rm -f "$id" >/dev/null
  fi
done
exit 0
