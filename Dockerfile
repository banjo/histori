# syntax=docker/dockerfile:1
# The histori sync server. It stores only ciphertext in /data.
FROM golang:1.27.3-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/histori ./cmd/histori

FROM alpine:3.22
RUN apk add --no-cache ca-certificates tini wget \
 && adduser -D -H -u 10001 histori \
 && mkdir /data && chown histori:histori /data
COPY --from=build /out/histori /usr/local/bin/histori
USER histori
ENV HISTORI_SERVER_ADDR=:8080 HISTORI_SERVER_DATA=/data
VOLUME /data
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
  CMD wget -qO- http://127.0.0.1:8080/healthz >/dev/null || exit 1
ENTRYPOINT ["/sbin/tini", "--", "histori"]
CMD ["serve"]
