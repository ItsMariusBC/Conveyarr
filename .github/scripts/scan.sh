#!/usr/bin/env bash
# Secrets, vulnérabilités et licences (jobs scan:* et image:test).
#   .github/scripts/scan.sh secrets           # historique git ; faux positif : sa valeur exacte dans .gitleaks.toml
#   .github/scripts/scan.sh vulnerabilities   # go.mod et package-lock.json
#   .github/scripts/scan.sh licenses          # GPL, AGPL et autres licences contraignantes refusées
#   .github/scripts/scan.sh image             # image chargée par image.sh test : Alpine, aria2, programme
# Vulnérabilités HIGH et CRITICAL refusées, sans correctif comprises. À accepter dans .trivyignore.
set -euo pipefail
cd "$(dirname "$0")/../.."

GITLEAKS=ghcr.io/gitleaks/gitleaks:v8.30.1@sha256:c00b6bd0aeb3071cbcb79009cb16a60dd9e0a7c60e2be9ab65d25e6bc8abbb7f
TRIVY=aquasec/trivy:0.77.0@sha256:6c905f47039ccead7e05e9c452b9a880e02d5a410d7eb6b70fa71fd9f7f54a36

mounts=(-v "$PWD:/src:ro")
trivy() {
  local command=$1
  shift
  docker run --rm "${mounts[@]}" -w /src "$TRIVY" "$command" --disable-telemetry \
    --skip-version-check --no-progress --timeout 15m --severity HIGH,CRITICAL --exit-code 1 "$@"
}

case "${1:-}" in
  secrets)
    # Le conteneur ne possède pas le dépôt : git le refuserait sans cette déclaration.
    docker run --rm "${mounts[@]}" -w /src -e GIT_CONFIG_COUNT=1 -e GIT_CONFIG_KEY_0=safe.directory \
      -e GIT_CONFIG_VALUE_0=/src "$GITLEAKS" git . --config .gitleaks.toml --redact --no-banner --verbose
    ;;
  vulnerabilities)
    trivy filesystem --scanners vuln --skip-dirs bin,demo,web/node_modules .
    ;;
  licenses)
    # Trivy lit la licence des modules Go dans leur code source.
    go mod download
    mounts+=(-v "$(go env GOMODCACHE):/root/go/pkg/mod:ro")
    trivy filesystem --scanners license --license-full --skip-dirs bin,demo,web/node_modules .
    ;;
  image)
    mounts+=(-v /var/run/docker.sock:/var/run/docker.sock)
    trivy image --scanners vuln conveyarr:test
    ;;
  *) echo "usage : .github/scripts/scan.sh secrets|vulnerabilities|licenses|image" >&2; exit 2 ;;
esac
