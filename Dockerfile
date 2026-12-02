FROM golang:1.24-bookworm AS build
WORKDIR /src
ENV CGO_ENABLED=0
COPY go.mod go.sum ./
RUN go mod download
COPY vless ./vless
COPY cmd/vlessgw ./cmd/vlessgw
RUN go test -mod=mod -tags with_utls ./vless ./cmd/vlessgw
RUN go build -mod=mod -tags with_utls -trimpath -ldflags="-s -w" -o /out/vlessgw ./cmd/vlessgw
FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /out/vlessgw /vlessgw
ENV GW_DATA=/data TZ=Europe/Moscow
ENTRYPOINT ["/vlessgw"]
