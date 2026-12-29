# shellcheck shell=bash
# À inclure : skopeo copie une image sans la modifier, d'une archive vers Docker ou un registre.
# Se connecte au registre avec le compte de docker login.
# Les étiquettes sans « -immutable » sont reconstruites chaque nuit et leur ancienne empreinte disparaît.
SKOPEO=quay.io/skopeo/stable:v1.25.1-immutable@sha256:497c4983a5dd1bfb85d953edabb534f6d34ddee7db19871d45a3f8eff0173281

skopeo() {
  docker run --rm -v "$PWD:/src:ro" -w /src -v /var/run/docker.sock:/var/run/docker.sock \
    -v "${DOCKER_CONFIG:-$HOME/.docker}:/auth:ro" -e REGISTRY_AUTH_FILE=/auth/config.json "$SKOPEO" "$@"
}
