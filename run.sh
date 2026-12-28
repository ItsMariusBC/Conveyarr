#!/usr/bin/env bash
# Compile et lance Conveyarr sur cet ordinateur (macOS ou Linux), sans Docker.
#
#   ./run.sh          avec ton compte Debrid-Link
#   ./run.sh --demo   avec un faux Debrid-Link, pour essayer sans rien toucher
#
# Conveyarr n'écoute que sur cet ordinateur. Pour y accéder depuis le réseau :
#   CONVEYARR_BIND=0.0.0.0 ./run.sh
set -euo pipefail
cd "$(dirname "$0")"

missing=()
for tool in go:go npm:node aria2c:aria2; do
  command -v "${tool%%:*}" >/dev/null || missing+=("${tool##*:}")
done
if [ ${#missing[@]} -gt 0 ]; then
  echo "Il manque : ${missing[*]}"
  if [ "$(uname)" = Darwin ]; then
    echo "Installe-les avec : brew install ${missing[*]}"
  else
    echo "Installe-les avec le gestionnaire de paquets de ta distribution."
  fi
  exit 1
fi

export CONVEYARR_PORT="${CONVEYARR_PORT:-8585}"
export CONVEYARR_BIND="${CONVEYARR_BIND:-127.0.0.1}"
data=.
if [ "${1:-}" = --demo ]; then
  data=demo
fi
export CONVEYARR_CONFIG="${CONVEYARR_CONFIG:-$PWD/$data/config}"
export CONVEYARR_DOWNLOADS="${CONVEYARR_DOWNLOADS:-$PWD/$data/downloads}"

echo "Compilation de l'interface…"
(cd web && npm ci --no-audit --no-fund --silent && npm run --silent build -- --logLevel error)
echo "Compilation de Conveyarr…"
mkdir -p bin
go build -o bin/conveyarr ./cmd/conveyarr

pids=()
trap '[ ${#pids[@]} -eq 0 ] || kill "${pids[@]}" 2>/dev/null || true' EXIT
if [ "$data" = demo ]; then
  go build -o bin/fakedebrid ./cmd/fakedebrid
  mkdir -p demo/library
  bin/fakedebrid -demo -dir demo/library &
  pids+=($!)
  export DEBRIDLINK_API_URL=http://127.0.0.1:8586/api/v2 DEBRIDLINK_API_KEY=demo
fi

url="http://localhost:$CONVEYARR_PORT"
(
  for _ in $(seq 50); do
    if curl -fs "$url/health" >/dev/null 2>&1; then
      echo
      echo "Conveyarr est prêt : $url (Ctrl+C pour arrêter)"
      if [ "$(uname)" = Darwin ]; then open "$url"; fi
      break
    fi
    sleep 0.2
  done
) &
bin/conveyarr
