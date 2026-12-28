#!/usr/bin/env bash
# Publie la version du tag (job release) : bin/image.tar sur ghcr.io, puis la version sur GitHub.
# Relançable : une version déjà publiée n'est jamais remplacée.
#   GITHUB_REF_NAME, GITHUB_REPOSITORY et GH_TOKEN viennent du job.
set -euo pipefail
cd "$(dirname "$0")/../.."
source .github/scripts/skopeo.sh

die() { echo "::error::$*" >&2; exit 1; }
VERSION=${GITHUB_REF_NAME#v}
IMAGE=${IMAGE:-ghcr.io/$(tr '[:upper:]' '[:lower:]' <<< "$GITHUB_REPOSITORY")}

echo "==> $IMAGE:$VERSION"
revision=$(skopeo inspect --retry-times 3 --format '{{index .Labels "org.opencontainers.image.revision"}}' \
  "docker://$IMAGE:$VERSION" 2> /dev/null || true)
if [[ -z $revision ]]; then
  skopeo copy --all --preserve-digests --retry-times 3 oci-archive:bin/image.tar "docker://$IMAGE:$VERSION"
elif [[ $revision == "$(git rev-parse HEAD)" ]]; then
  echo "Image déjà publiée, gardée telle quelle"
else
  die "La version $VERSION est déjà publiée depuis le commit $revision. Choisis un autre numéro."
fi

# GitHub crée le paquet en privé, et seul son propriétaire peut le rendre public.
skopeo inspect --no-creds --retry-times 3 "docker://$IMAGE:$VERSION" > /dev/null ||
  die "L'image est publiée mais privée. Ouvre la page du paquet sur GitHub, Package settings, Change visibility, Public. Relance ensuite ce job."

prerelease=true latest=false
if [[ $VERSION != *-* ]]; then
  prerelease=false
  versions=$(skopeo list-tags --retry-times 3 "docker://$IMAGE" | jq -r '.Tags[]')
  versions=$(printf '%s\n' "$versions" "$VERSION" | grep -Ex '[0-9]+(\.[0-9]+){2}' | sort -Vru)
  # Chaque alias suit la version stable la plus haute de sa série.
  for alias in latest "${VERSION%%.*}" "${VERSION%.*}"; do
    series=$alias.
    [[ $alias != latest ]] || series=
    top=$(awk -v series="$series" 'index($0, series) == 1 && !found {print; found = 1}' <<< "$versions")
    [[ $VERSION == "$top" ]] || continue
    echo "==> $IMAGE:$alias"
    skopeo copy --all --preserve-digests --retry-times 3 "docker://$IMAGE:$VERSION" "docker://$IMAGE:$alias"
    [[ $alias != latest ]] || latest=true
  done
fi

echo "==> Version $GITHUB_REF_NAME sur GitHub"
flags=(--prerelease="$prerelease" --latest="$latest")
if gh release view "$GITHUB_REF_NAME" > /dev/null 2>&1; then
  gh release edit "$GITHUB_REF_NAME" "${flags[@]}" --draft=false
else
  gh release create "$GITHUB_REF_NAME" "${flags[@]}" --verify-tag --title "Conveyarr $GITHUB_REF_NAME" \
    --generate-notes --notes "Image Docker : \`$IMAGE:$VERSION\`"
fi
