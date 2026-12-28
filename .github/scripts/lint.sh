#!/usr/bin/env bash
# Workflow et scripts shell (job ci:lint).
set -euo pipefail
cd "$(dirname "$0")/../.."

ACTIONLINT=rhysd/actionlint:1.7.12@sha256:b1934ee5f1c509618f2508e6eb47ee0d3520686341fec936f3b79331f9315667

docker run --rm -v "$PWD:/src:ro" -w /src "$ACTIONLINT" -color
docker run --rm -v "$PWD:/src:ro" -w /src --entrypoint shellcheck "$ACTIONLINT" run.sh docker/*.sh .github/scripts/*.sh
echo "Workflow et scripts sans erreur"
