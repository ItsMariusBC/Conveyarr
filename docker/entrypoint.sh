#!/bin/sh
# Runs Conveyarr as PUID:PGID, so that Radarr and Sonarr can move its files.
set -e
umask "${UMASK:-002}"
if [ "$(id -u)" != 0 ]; then
  exec conveyarr "$@"
fi
owner="${PUID:-1000}:${PGID:-1000}"
mkdir -p "$CONVEYARR_CONFIG"
chown -R "$owner" "$CONVEYARR_CONFIG"
if [ ! -d "$CONVEYARR_DOWNLOADS" ]; then
  mkdir -p "$CONVEYARR_DOWNLOADS"
  chown "$owner" "$CONVEYARR_DOWNLOADS"
fi
exec su-exec "$owner" conveyarr "$@"
