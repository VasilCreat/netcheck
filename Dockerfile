# Use local python if available, otherwise minimal
FROM python:3.12-alpine
# iputils — полноценный ping, iperf3 — замер скорости, tzdata — время
RUN apk add --no-cache iputils iperf3 tzdata || true
WORKDIR /app
COPY VERSION whatsnew.py netcheck.py docker-compose.yml ./
COPY nc ./nc
COPY web ./web
ENV PYTHONUNBUFFERED=1 PYTHONDONTWRITEBYTECODE=1
EXPOSE 8088 5201
CMD ["python3", "netcheck.py"]
