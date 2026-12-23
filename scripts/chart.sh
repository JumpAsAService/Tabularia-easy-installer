#!/bin/sh
# Takes the Helm chart of a released Tabularia from a clone of it, at the release's tag:
# the installer carries the chart that release was tested with, not today's.
#   scripts/chart.sh ../Tabularia 1.5.4
set -eu
clone=$1; version=$2
here=$(cd "$(dirname "$0")/.." && pwd)
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
git -C "$clone" archive "v$version" infrastructure/helm/tabularia | tar -x -C "$tmp"
tar -czf "$here/install/assets/chart.tgz" -C "$tmp/infrastructure/helm" --sort=name --owner=0 --group=0 --mtime='2000-01-01' tabularia
printf '%s\n' "$version" > "$here/install/assets/VERSION"
