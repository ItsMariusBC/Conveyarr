#!/usr/bin/env bash
# Compile et lance Conveyarr sur cet ordinateur (macOS ou Linux), sans Docker.
#
#   ./run.sh          avec ton débrideur
#   ./run.sh --demo   avec un faux débrideur, pour essayer sans rien toucher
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

echo "Compilation de l'interface…"
(cd web && npm ci --no-audit --no-fund && npm run build -- --logLevel error)
echo "Compilation de Conveyarr…"
mkdir -p bin
go build -o bin/conveyarr ./cmd/conveyarr

if [ "${1:-}" = --demo ]; then
  export CONVEYARR_CONFIG="$PWD/demo/config" CONVEYARR_DOWNLOADS="$PWD/demo/downloads"
  unset ARIA2_RPC_URL ARIA2_RPC_SECRET ARIA2_BIN CONVEYARR_RESET_LOGIN
  go build -o bin/fakedebrid ./cmd/fakedebrid
  exec 3< <(exec bin/fakedebrid -demo -dir demo/library -addr 127.0.0.1:0)
  pid=$!
  trap 'kill "$pid" 2>/dev/null || true' EXIT
  read -r addr <&3
  exec 3<&-
  export DEBRIDLINK_API_URL="http://$addr/api/v2" DEBRIDLINK_API_KEY=demo TORBOX_API_URL="http://$addr"
  export ALLDEBRID_API_URL="http://$addr"
  export REALDEBRID_API_URL="http://$addr" PREMIUMIZE_API_URL="http://$addr"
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
