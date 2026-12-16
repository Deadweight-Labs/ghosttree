#!/bin/bash
# Baut das Image für die Fail-to-Pass-Läufe: build.sh [<tag>]
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
tag=${1:-${REPLAY_IMAGE:-replay-go:local}}
docker build -f "$here/go.Dockerfile" -t "$tag" "$here"
echo "Image $tag gebaut"
