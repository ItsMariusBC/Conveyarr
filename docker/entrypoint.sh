#!/bin/sh
# Runs Conveyarr as PUID:PGID, so that Radarr and Sonarr can move its files.
set -e
if [ "$#" -gt 0 ]; then
  exec conveyarr "$@"
fi
umask "${UMASK:-002}"
if [ "$(id -u)" != 0 ]; then
  exec conveyarr
fi
owner="${PUID:-1000}:${PGID:-1000}"
if [ ! -d "$CONVEYARR_DOWNLOADS" ]; then
  mkdir -p "$CONVEYARR_DOWNLOADS"
  chown "$owner" "$CONVEYARR_DOWNLOADS"
fi
if ! probe=$(su-exec "$owner" mktemp "$CONVEYARR_DOWNLOADS/.conveyarr-XXXXXX"); then
  echo "Accorde à $owner le droit d'écrire dans $CONVEYARR_DOWNLOADS et ses fichiers en cours." >&2
  exit 1
fi
rm "$probe"
mkdir -p "$CONVEYARR_CONFIG"
chown -R "$owner" "$CONVEYARR_CONFIG"
exec su-exec "$owner" conveyarr
