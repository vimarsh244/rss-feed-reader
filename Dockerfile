# ---- build ----
FROM golang:1.26-alpine AS build
WORKDIR /src
ENV CGO_ENABLED=0 GOTOOLCHAIN=auto
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=docker
RUN go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/feedreader ./cmd/feedreader

# ---- runtime ----
FROM alpine:3.22
RUN apk add --no-cache ca-certificates tzdata \
 && adduser -D -H -u 10001 app \
 && mkdir -p /data && chown app /data
COPY --from=build /out/feedreader /usr/local/bin/feedreader
USER app
ENV DATA_DIR=/data LISTEN_ADDR=:8080
VOLUME ["/data"]
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 CMD ["feedreader", "healthcheck"]
ENTRYPOINT ["feedreader"]
