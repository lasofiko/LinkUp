# syntax=docker/dockerfile:1
# Многоэтапная сборка всех сервисов стенда фиксированными образами.
FROM golang:1.27.1-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/linkup ./cmd/linkup \
 && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/ranking ./cmd/ranking \
 && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/profile-api ./cmd/profile-api \
 && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/migrate ./cmd/migrate \
 && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/fixtures ./cmd/fixtures

FROM alpine:3.21 AS base
RUN apk add --no-cache ca-certificates \
 && addgroup -S app && adduser -S -G app app
USER app
WORKDIR /app

FROM base AS backend
COPY --from=build /out/linkup /app/linkup
EXPOSE 8080
STOPSIGNAL SIGTERM
ENTRYPOINT ["/app/linkup"]

FROM base AS ranking
COPY --from=build /out/ranking /app/ranking
EXPOSE 8082
STOPSIGNAL SIGTERM
ENTRYPOINT ["/app/ranking"]

FROM base AS profile-api
COPY --from=build /out/profile-api /app/profile-api
EXPOSE 8081
STOPSIGNAL SIGTERM
ENTRYPOINT ["/app/profile-api"]

FROM base AS migrate
COPY --from=build /out/migrate /app/migrate
ENTRYPOINT ["/app/migrate"]

FROM base AS fixtures
COPY --from=build /out/fixtures /app/fixtures
ENTRYPOINT ["/app/fixtures"]
