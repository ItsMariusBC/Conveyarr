# shellcheck shell=bash
# À inclure : skopeo copie une image sans la modifier, d'une archive vers Docker ou un registre.
# Se connecte au registre avec le compte de docker login.
SKOPEO=quay.io/skopeo/stable:v1.25.1@sha256:ad6aa2b49df5d4307fbb1e414cae61b6e4cd11a50ff9dc3e1d30c6461e7b02ca

skopeo() {
  docker run --rm -v "$PWD:/src:ro" -w /src -v /var/run/docker.sock:/var/run/docker.sock \
    -v "${DOCKER_CONFIG:-$HOME/.docker}:/auth:ro" -e REGISTRY_AUTH_FILE=/auth/config.json "$SKOPEO" "$@"
}
