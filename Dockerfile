FROM --platform=$BUILDPLATFORM node:24-alpine AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web ./
RUN npm run build

FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
ARG TARGETOS TARGETARCH VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY --from=web /src/internal/server/dist ./internal/server/dist
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o /out/conveyarr ./cmd/conveyarr

FROM alpine:3.24
RUN apk upgrade --no-cache && apk add --no-cache aria2 ca-certificates su-exec tini tzdata
COPY --from=build /out/conveyarr /usr/local/bin/conveyarr
COPY docker/entrypoint.sh /usr/local/bin/entrypoint.sh
ENV CONVEYARR_CONFIG=/config \
    CONVEYARR_DOWNLOADS=/data/downloads \
    PUID=1000 PGID=1000 UMASK=002
EXPOSE 8585
VOLUME /config
HEALTHCHECK --interval=30s --timeout=6s --start-period=15s CMD ["conveyarr", "healthcheck"]
ENTRYPOINT ["tini", "--", "entrypoint.sh"]
