#!/usr/bin/env bash
# Imprime version=<version de l'image> (job ci:lint) : celle du tag, sinon dev-<commit>.
# Refuse un tag mal formé ou posé hors de main, avant de lancer quoi que ce soit.
set -euo pipefail

if [[ ${GITHUB_REF_TYPE:-} != tag ]]; then
  echo "version=dev-$(git rev-parse --short=7 HEAD)"
  exit 0
fi

number='(0|[1-9][0-9]*)'
id="($number|[0-9]*[A-Za-z-][0-9A-Za-z-]*)"
# 128 caractères : la limite d'un tag d'image.
if [[ ! $GITHUB_REF_NAME =~ ^v${number}[.]${number}[.]${number}(-${id}([.]${id})*)?$ || ${#GITHUB_REF_NAME} -gt 129 ]]; then
  echo "::error::Utilise un tag comme v1.2.3 ou v1.2.3-rc.1, sans métadonnées et limité à 128 caractères après le v." >&2
  exit 1
fi
if ! git merge-base --is-ancestor HEAD origin/main; then
  echo "::error::$GITHUB_REF_NAME ne désigne pas un commit de main. Fusionne d'abord, puis pose le tag sur main." >&2
  exit 1
fi
echo "version=${GITHUB_REF_NAME#v}"
