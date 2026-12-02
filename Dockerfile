FROM python:3.12-alpine
# iputils — полноценный ping (с запретом фрагментации для поиска MTU), iperf3 — замер скорости,
# tzdata — чтобы TZ=Europe/Moscow действительно работал (время в журналах и тихие часы)
RUN apk add --no-cache iputils iperf3 tzdata
WORKDIR /app
COPY VERSION whatsnew.py netcheck.py docker-compose.yml ./
COPY nc ./nc
COPY web ./web
ENV PYTHONUNBUFFERED=1 PYTHONDONTWRITEBYTECODE=1
EXPOSE 8088 5201
STOPSIGNAL SIGTERM
CMD ["python3", "/app/netcheck.py"]
