#!/usr/bin/env bash
# Serveur en Go (jobs server:*).
#   .github/scripts/server.sh lint   # format, go.mod à jour, go vet, staticcheck
#   .github/scripts/server.sh test   # tests avec détection des accès concurrents, taux de couverture
set -euo pipefail
cd "$(dirname "$0")/../.."

case "${1:-}" in
  lint)
    unformatted=$(gofmt -l cmd internal)
    if [[ -n $unformatted ]]; then
      echo "À passer dans gofmt -w :" >&2
      echo "$unformatted" >&2
      exit 1
    fi
    go mod tidy -diff
    go vet ./...
    go run honnef.co/go/tools/cmd/staticcheck@2026.2.2 ./...
    ;;
  test)
    # Sans aria2, les tests qui en dépendent sont sautés et la CI resterait verte.
    command -v aria2c > /dev/null || { echo "Installe aria2 : des tests en ont besoin." >&2; exit 1; }
    mkdir -p bin
    go test -race -timeout 20m -coverprofile=bin/coverage.out ./...
    total=$(go tool cover -func=bin/coverage.out | awk 'END {print $NF}')
    echo "Couverture du serveur : $total" | tee -a "${GITHUB_STEP_SUMMARY:-/dev/null}"

    # run.sh --demo lit cette adresse sur la sortie du faux débrideur.
    go build -o bin/fakedebrid ./cmd/fakedebrid
    exec 3< <(exec bin/fakedebrid -addr 127.0.0.1:0 -dir "$(mktemp -d)")
    trap 'kill "$!"' EXIT
    read -r addr <&3
    curl -fsS -H 'Authorization: Bearer demo' "http://$addr/api/v2/account/infos" > /dev/null
    echo "Faux débrideur joignable sur $addr"
    ;;
  *) echo "usage : .github/scripts/server.sh lint|test" >&2; exit 2 ;;
esac
