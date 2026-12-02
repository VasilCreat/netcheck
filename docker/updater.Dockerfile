# Установщик обновлений — отдельный маленький контейнер без сети.
# Доступ к Docker (docker.sock) есть только у него; NetCheck его не получает.
FROM docker:26-cli
RUN apk add --no-cache bash rsync tar coreutils findutils curl \
 && (docker compose version >/dev/null 2>&1 || apk add --no-cache docker-cli-compose)
ENTRYPOINT ["bash", "/project/docker/updater-loop.sh"]
