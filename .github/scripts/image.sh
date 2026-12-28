#!/usr/bin/env bash
# Image Docker (jobs image:*).
#   .github/scripts/image.sh build <version>       # bin/image.tar, pour Intel, AMD et ARM en 64 bits
#   .github/scripts/image.sh test [amd64|arm64]    # charge l'image de bin/image.tar (conveyarr:test) et s'en sert :
#                                                  # compte, torrent téléchargé avec un faux débrideur, arrêt
set -euo pipefail
cd "$(dirname "$0")/../.."
source .github/scripts/skopeo.sh

case "${1:-}" in
  build)
    description="Remplace qBittorrent pour Radarr, Sonarr et Prowlarr, via Debrid-Link ou TorBox et aria2"
    mkdir -p bin
    # GitHub affiche la description de l'index quand une image vise plusieurs processeurs.
    docker buildx build . \
      --platform linux/amd64,linux/arm64 \
      --build-arg "VERSION=${2:?version absente}" \
      --label org.opencontainers.image.title=Conveyarr \
      --label "org.opencontainers.image.description=$description" \
      --label org.opencontainers.image.source=https://github.com/ItsMariusBC/Conveyarr \
      --label "org.opencontainers.image.version=$2" \
      --label "org.opencontainers.image.revision=$(git rev-parse HEAD)" \
      --annotation "index:org.opencontainers.image.description=$description" \
      --provenance mode=max \
      --output type=oci,dest=bin/image.tar
    ;;
  test)
    arch=${2:-$(docker version --format '{{.Server.Arch}}')}
    image=conveyarr:test
    skopeo --override-arch "$arch" copy oci-archive:bin/image.tar "docker-daemon:$image"

    tmp=$(mktemp -d)
    network=conveyarr-test-$$ debrid=conveyarr-test-debrid-$$ app=conveyarr-test-app-$$
    finish() {
      status=$?
      ((status == 0)) || docker logs "$app" || true
      docker rm -fv "$app" "$debrid" > /dev/null 2>&1 || true
      docker network rm "$network" > /dev/null 2>&1 || true
      rm -rf "$tmp"
      exit "$status"
    }
    trap finish EXIT
    ok() { echo "ok : $*"; }
    die() { echo "échec : $*" >&2; exit 1; }

    film=Film.2020.1080p.WEB.x264-TEST.mkv
    mkdir "$tmp/library"
    head -c 5000000 /dev/urandom > "$tmp/library/$film"
    CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -o "$tmp/fakedebrid" ./cmd/fakedebrid

    docker network create "$network" > /dev/null
    docker run -d --name "$debrid" --network "$network" --platform "linux/$arch" -v "$tmp:/test:ro" \
      --entrypoint /test/fakedebrid "$image" -dir /test/library -addr 0.0.0.0:8586 > /dev/null
    docker run -d --name "$app" --network "$network" --platform "linux/$arch" -p 127.0.0.1::8585 -v /data \
      -e PUID=1234 -e PGID=1235 -e "DEBRIDLINK_API_URL=http://$debrid:8586/api/v2" -e DEBRIDLINK_API_KEY=demo \
      "$image" > /dev/null

    # until_is <attendu> <commande…> : attend une minute au plus.
    until_is() {
      local want=$1 got=
      shift
      for _ in $(seq 60); do
        got=$("$@" 2>&1 || true)
        [[ $got != "$want" ]] || return 0
        sleep 1
      done
      die "« $got » au lieu de « $want »"
    }
    until_is healthy docker inspect -f '{{.State.Health.Status}}' "$app"
    ok "démarrée ($arch), version $(docker exec "$app" conveyarr version)"

    url=http://$(docker port "$app" 8585/tcp | head -1)
    page=$(curl -fsS "$url/")
    script=$(grep -o 'assets/[^"]*\.js' <<< "$page" | head -1) || die "la page d'accueil ne charge aucun script"
    curl -fsS -o /dev/null "$url/$script"
    ok "interface servie"

    api() { curl -fsS -b "$tmp/cookies" -c "$tmp/cookies" -H 'X-Conveyarr: 1' "$@"; }
    api -H 'Content-Type: application/json' -d '{"username":"test","password":"test-de-l-image"}' "$url/api/setup" > /dev/null
    hash=$(printf %s "$film" | openssl sha1 | awk '{print $NF}')
    api -F "urls=magnet:?xt=urn:btih:$hash&dn=$film" "$url/api/add" > /dev/null
    phase() { api "$url/api/state" | jq -r '.items[0].phase'; }
    until_is "done" phase

    path=$(docker exec "$app" find /data/downloads -name "$film")
    [[ $(docker exec "$app" cat "$path" | openssl sha256) == "$(openssl sha256 < "$tmp/library/$film")" ]] ||
      die "le fichier téléchargé diffère de l'original"
    owner=$(docker exec "$app" stat -c %u:%g "$path")
    [[ $owner == 1234:1235 ]] || die "le fichier appartient à $owner au lieu de PUID:PGID"
    ok "torrent téléchargé, au nom de PUID:PGID"

    docker stop -t 20 "$app" > /dev/null
    code=$(docker inspect -f '{{.State.ExitCode}}' "$app")
    [[ $code == 0 ]] || die "code $code à l'arrêt"
    ok "arrêt propre"
    ;;
  *) echo "usage : .github/scripts/image.sh build <version> | test [amd64|arm64]" >&2; exit 2 ;;
esac
