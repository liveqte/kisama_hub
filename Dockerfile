# kisama-hub — 多阶段构建（golang 构建 → 最小运行镜像）
FROM golang:1.22-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -ldflags="-s -w" -o /out/kisama-hub .

FROM alpine:3.20
RUN apk add --no-cache ca-certificates && adduser -D -H -s /sbin/nologin hub
COPY --from=build /out/kisama-hub /usr/local/bin/kisama-hub
USER hub
EXPOSE 8080
ENV HUB_PORT=8080
ENTRYPOINT ["kisama-hub"]
