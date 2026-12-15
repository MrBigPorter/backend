# syntax=docker/dockerfile:1

# 一个 build 阶段产出全部静态二进制；
# api/relay/worker 各用一个运行阶段，互不携带对方的依赖。
FROM golang:1.27.5-alpine AS build
WORKDIR /src

# 先只拷依赖清单，go mod download 的层可以缓存。
COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/api . \
    && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/migrate ./cmd/migrate \
    && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/outbox-relay ./cmd/outbox-relay \
    && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/transcode-worker ./cmd/transcode-worker \
    && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/mail-worker ./cmd/mail-worker

# api：HTTP 服务；同一个镜像里的 migrate 供部署时一次性执行。
FROM alpine:3.22 AS api
RUN apk upgrade --no-cache && apk add --no-cache ca-certificates
WORKDIR /app
COPY --from=build /out/api ./api
COPY --from=build /out/migrate ./migrate
COPY config ./config
USER nobody
EXPOSE 8080
ENTRYPOINT ["./api"]

# outbox-relay：只连 PostgreSQL + Kafka，不需要 ffmpeg。
FROM alpine:3.22 AS relay
# 基础镜像里的 openssl/busybox 常落后于仓库；先升级再装，避免 Trivy 扫出已修复的 CVE。
RUN apk upgrade --no-cache && apk add --no-cache ca-certificates
WORKDIR /app
COPY --from=build /out/outbox-relay ./outbox-relay
COPY config ./config
USER nobody
ENTRYPOINT ["./outbox-relay"]

# transcode-worker：ffmpeg/ffprobe 是它真正干活的程序。
FROM alpine:3.22 AS worker
RUN apk upgrade --no-cache && apk add --no-cache ca-certificates ffmpeg
WORKDIR /app
COPY --from=build /out/transcode-worker ./transcode-worker
COPY config ./config
USER nobody
ENTRYPOINT ["./transcode-worker"]

# mail-worker：只连 PostgreSQL + Kafka + SMTP，不需要 ffmpeg。
FROM alpine:3.22 AS mail-worker
RUN apk upgrade --no-cache && apk add --no-cache ca-certificates
WORKDIR /app
COPY --from=build /out/mail-worker ./mail-worker
COPY config ./config
USER nobody
ENTRYPOINT ["./mail-worker"]
